package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/setup"
)

// maxBody bounds JSON request bodies.
const maxBody = 64 << 10

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		// Say what was wrong (an unknown field, a value of the wrong type), so a client
		// that sends the wrong shape finds out which part (#71). Decoder errors name
		// fields and types, never the values sent.
		msg := "invalid JSON body"
		var syntax *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		switch {
		case strings.HasPrefix(err.Error(), "json: unknown field "):
			msg += ": " + strings.TrimPrefix(err.Error(), "json: ")
		case errors.As(err, &typeErr):
			msg += fmt.Sprintf(": %s should be %s, not %s", typeErr.Field, typeErr.Type, typeErr.Value)
		case errors.As(err, &syntax):
			msg += ": not valid JSON"
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return false
	}
	return true
}

// unavailableMessage explains an App Store outage to someone trying to log in.
const unavailableMessage = "The App Store isn't answering, so logins can't be checked right now. Flowmon is still collecting Flows."

// busyMessage answers a password check that came while too many others were running.
const busyMessage = "Flowmon is busy checking other passwords; try again in a moment."

func errorJSON(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// passwordRefused answers a password auth.CheckPassword didn't accept; wrong is the
// message for a wrong one.
func passwordRefused(w http.ResponseWriter, err error, wrong string) {
	var rl auth.RateLimitError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(rl.RetryAfter.Seconds())+1))
		errorJSON(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
	case errors.Is(err, auth.ErrBusy):
		w.Header().Set("Retry-After", "1")
		errorJSON(w, http.StatusServiceUnavailable, busyMessage)
	default:
		errorJSON(w, http.StatusForbidden, wrong)
	}
}

type userJSON struct {
	Username    string            `json:"username"`
	Role        auth.Role         `json:"role"`
	Permissions []auth.Permission `json:"permissions"`
	// MustChangePassword sends the user to the change-password screen.
	MustChangePassword bool `json:"mustChangePassword"`
	// MustSetUpTwoFactor sends the user to the two-factor setup screen.
	MustSetUpTwoFactor bool `json:"mustSetUpTwoFactor"`
}

// principalOf is who a stored user acts as. A role this version doesn't know (a newer
// Flowmon wrote it) grants nothing.
func principalOf(u appstore.User) auth.Principal {
	role, _ := auth.ParseRole(u.Role)
	return auth.Principal{UserID: u.ID, Username: u.Username, Role: role, MustChangePassword: u.MustChangePassword}
}

// sessionPrincipal is principalOf plus what only the policy knows: whether the user
// still has to set up two-factor sign-in. API tokens skip that, so they use principalOf.
func sessionPrincipal(ctx context.Context, opts Options, u appstore.User) auth.Principal {
	p := principalOf(u)
	p.MustSetUpTwoFactor = opts.Auth.MustSetUpTwoFactor(ctx, u)
	return p
}

func sessionUser(ctx context.Context, opts Options, u appstore.User) map[string]userJSON {
	p := sessionPrincipal(ctx, opts, u)
	return map[string]userJSON{"user": {p.Username, p.Role, p.Role.Permissions(), p.MustChangePassword, p.MustSetUpTwoFactor}}
}

// registerAuth adds setup and login endpoints. They are reachable without a session.
func registerAuth(mux *http.ServeMux, opts Options) {
	if opts.Setup == nil || opts.Auth == nil {
		return
	}
	setupError := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, setup.ErrBadToken):
			errorJSON(w, http.StatusForbidden, "wrong setup token: copy it from Flowmon's logs")
		case errors.Is(err, setup.ErrWrongStep), errors.Is(err, setup.ErrLocked):
			errorJSON(w, http.StatusConflict, strings.TrimPrefix(err.Error(), "setup: "))
		case errors.Is(err, setup.ErrBadUsername), errors.Is(err, auth.ErrWeakPassword), errors.Is(err, appstore.ErrExists):
			errorJSON(w, http.StatusBadRequest, strings.TrimPrefix(strings.TrimPrefix(err.Error(), "setup: "), "appstore: "))
		default:
			// Connection and validation errors: show them, they are what the user must fix.
			// They never contain the password.
			errorJSON(w, http.StatusBadRequest, err.Error())
		}
	}
	// Wrong setup tokens count against the client's source, on a limiter of their own
	// so they never hold up a login.
	setupLimiter := auth.NewLimiter(10, 15*time.Minute)
	// setupStep runs one step of setup and reports whether it succeeded, having
	// answered the request if not. Once setup is done there is nothing to guess, so
	// nothing is run or counted.
	setupStep := func(w http.ResponseWriter, r *http.Request, run func() error) bool {
		if opts.Setup.Done(r.Context()) {
			errorJSON(w, http.StatusConflict, "setup is already done")
			return false
		}
		src, now := opts.Auth.Source(r), opts.Now()
		if ok, wait := setupLimiter.Reserve(src, now); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			errorJSON(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
			return false
		}
		err := run()
		if !errors.Is(err, setup.ErrBadToken) {
			setupLimiter.Refund(src, now)
		}
		if err != nil {
			setupError(w, err)
			return false
		}
		return true
	}

	mux.HandleFunc("GET /api/setup/status", func(w http.ResponseWriter, r *http.Request) {
		st, err := opts.Setup.Status(r.Context())
		if err != nil {
			opts.Logger.Error("setup status", "err", err)
			errorJSON(w, http.StatusServiceUnavailable, "the App Store isn't available")
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	type databaseRequest struct {
		Token    string         `json:"token"`
		Database setup.Database `json:"database"`
	}
	mux.HandleFunc("POST /api/setup/database/test", func(w http.ResponseWriter, r *http.Request) {
		var req databaseRequest
		if !readJSON(w, r, &req) || !setupStep(w, r, func() error { return opts.Setup.TestDatabase(r.Context(), req.Token, req.Database) }) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/setup/database", func(w http.ResponseWriter, r *http.Request) {
		var req databaseRequest
		if !readJSON(w, r, &req) || !setupStep(w, r, func() error { return opts.Setup.ConfigureDatabase(r.Context(), req.Token, req.Database) }) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/setup/admin", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Token    string `json:"token"`
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if !readJSON(w, r, &req) || !setupStep(w, r, func() error {
			return opts.Setup.CreateAdmin(r.Context(), w, r, req.Token, req.Username, req.Password)
		}) {
			return
		}
		opts.audit.record(r, appstore.AuditEntry{Username: strings.ToLower(strings.TrimSpace(req.Username)), Action: "setup admin",
			TargetKind: "users", Target: strings.ToLower(strings.TrimSpace(req.Username)), Summary: "first admin created in setup"})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		user, err := opts.Auth.Login(r.Context(), w, r, req.Username, req.Password)
		var rl auth.RateLimitError
		var second auth.SecondFactorRequired
		switch {
		case errors.As(err, &second):
			opts.audit.record(r, appstore.AuditEntry{UserID: user.ID, Username: user.Username, Action: "auth 2fa required", Summary: "password accepted; waiting for a second factor"})
			writeJSON(w, http.StatusOK, map[string]any{"twoFactor": map[string]any{"challenge": second.Challenge, "expiresIn": int(second.ExpiresIn.Seconds())}})
		case err == nil:
			opts.audit.record(r, appstore.AuditEntry{UserID: user.ID, Username: user.Username, Action: "auth login", Summary: "signed in with a password"})
			writeJSON(w, http.StatusOK, sessionUser(r.Context(), opts, user))
		case errors.As(err, &rl):
			// The failure that started the block was recorded; refusals during it aren't.
			w.Header().Set("Retry-After", strconv.Itoa(int(rl.RetryAfter.Seconds())+1))
			errorJSON(w, http.StatusTooManyRequests, "too many failed logins; try again later")
		case errors.Is(err, auth.ErrBadCredentials):
			summary := "wrong username or password"
			if errors.Is(err, auth.ErrLockedOut) {
				summary += "; further attempts refused for a while"
			}
			opts.audit.record(r, appstore.AuditEntry{Username: req.Username, Action: "auth login", Outcome: appstore.AuditFailed, Summary: summary})
			errorJSON(w, http.StatusUnauthorized, "wrong username or password")
		case errors.Is(err, auth.ErrBusy):
			w.Header().Set("Retry-After", "1")
			errorJSON(w, http.StatusServiceUnavailable, busyMessage)
		case errors.Is(err, auth.ErrNoStore):
			errorJSON(w, http.StatusServiceUnavailable, "the App Store isn't available")
		case errors.Is(err, auth.ErrUnavailable):
			errorJSON(w, http.StatusServiceUnavailable, unavailableMessage)
		default:
			opts.Logger.Error("login", "err", err)
			errorJSON(w, http.StatusServiceUnavailable, "the App Store isn't available")
		}
	})
	registerTwoFactorLogin(mux, opts)
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		// Who is signing out has to be read before the session ends.
		if user, err := opts.Auth.Authenticate(r.Context(), r); err == nil {
			opts.audit.record(r, appstore.AuditEntry{UserID: user.ID, Username: user.Username, Action: "auth logout", Summary: "signed out"})
		}
		if err := opts.Auth.Logout(r.Context(), w, r); err != nil {
			opts.Logger.Warn("logout", "err", err)
		}
		out := map[string]any{"ok": true}
		// A session that came from single sign-on ends the provider's session too.
		if c, err := r.Cookie(ssoCookie); err == nil && c.Value != "" && opts.SSO != nil {
			http.SetCookie(w, &http.Cookie{Name: ssoCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: opts.Auth.SecureCookie(r), SameSite: http.SameSiteLaxMode})
			if to := opts.SSO.EndSessionURL(r.Context()); to != "" {
				out["redirect"] = to
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		user, err := opts.Auth.Authenticate(r.Context(), r)
		if err != nil {
			unauthenticated(w, opts, err)
			return
		}
		writeJSON(w, http.StatusOK, sessionUser(r.Context(), opts, user))
	})
}

func unauthenticated(w http.ResponseWriter, opts Options, err error) {
	var rl auth.RateLimitError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(rl.RetryAfter.Seconds())+1))
		errorJSON(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
	case errors.Is(err, auth.ErrBadToken):
		w.Header().Set("WWW-Authenticate", `Bearer realm="flowmon"`)
		errorJSON(w, http.StatusUnauthorized, "invalid or expired API token")
	case errors.Is(err, auth.ErrNoSession):
		errorJSON(w, http.StatusUnauthorized, "unauthenticated")
	case errors.Is(err, auth.ErrNoStore):
		errorJSON(w, http.StatusUnauthorized, "setup_required")
	case errors.Is(err, auth.ErrUnavailable):
		// The App Store monitor logs the outage once; don't log every request.
		errorJSON(w, http.StatusServiceUnavailable, unavailableMessage)
	default:
		opts.Logger.Error("checking session", "err", err)
		errorJSON(w, http.StatusServiceUnavailable, "the App Store isn't available")
	}
}

// requireSession lets requests through only with a valid session.
func requireSession(next http.Handler, opts Options) http.Handler {
	if opts.Auth == nil {
		// Tests only: with no auth configured the API is open.
		open := auth.Principal{Username: "unknown", Role: auth.RoleAdmin}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), open)))
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := authenticateRequest(r, opts)
		if err != nil {
			unauthenticated(w, opts, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
	})
}

// authenticateRequest resolves who r is from its bearer token or its session, reading the
// user fresh each time. Long-lived handlers call it again to see whether access has ended.
func authenticateRequest(r *http.Request, opts Options) (auth.Principal, error) {
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		user, grant, err := opts.Auth.AuthenticateToken(r.Context(), r, bearer)
		if err != nil {
			return auth.Principal{}, err
		}
		// A token is its own credential: it keeps working after an admin resets
		// its owner's password. Their role is read fresh, so it still limits it.
		p := principalOf(user)
		p.MustChangePassword = false
		p.Token = &grant
		return p, nil
	}
	user, err := opts.Auth.Authenticate(r.Context(), r)
	if err != nil {
		return auth.Principal{}, err
	}
	return sessionPrincipal(r.Context(), opts, user), nil
}
