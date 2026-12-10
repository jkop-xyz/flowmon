package httpserver

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
)

const (
	twoFactorUnavailable = "two-factor sign-in isn't available: Flowmon has no key to seal secrets with"
	// wrongCode is the same whether the code was a wrong app code or a wrong recovery
	// code, so a guess learns nothing.
	wrongCode = "that code is wrong"
)

// factorFailure answers a wrong, reused or rate-limited second factor, and reports
// whether err was one.
func factorFailure(w http.ResponseWriter, err error) bool {
	var rl auth.RateLimitError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(rl.RetryAfter.Seconds())+1))
		errorJSON(w, http.StatusTooManyRequests, "too many wrong codes; try again later")
	case errors.Is(err, auth.ErrCodeReused):
		errorJSON(w, http.StatusForbidden, "that code was already used; wait for the next one")
	case errors.Is(err, auth.ErrBadCode):
		errorJSON(w, http.StatusForbidden, wrongCode)
	default:
		return false
	}
	return true
}

// registerTwoFactorLogin adds the second step of signing in. It is reachable without a
// session, so it is limited per client address, per user and per pending login.
func registerTwoFactorLogin(mux *http.ServeMux, opts Options) {
	mux.HandleFunc("POST /api/auth/login/2fa", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Challenge string `json:"challenge"`
			Code      string `json:"code"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		user, method, err := opts.Auth.CompleteLogin(r.Context(), w, r, req.Challenge, req.Code)
		entry := appstore.AuditEntry{UserID: user.ID, Username: user.Username, Action: "auth 2fa failed", Outcome: appstore.AuditFailed}
		var rl auth.RateLimitError
		switch {
		case err == nil:
			summary := "signed in with a password and an authenticator code"
			if method == auth.MethodRecovery {
				summary = "signed in with a password and a recovery code"
			}
			opts.audit.record(r, appstore.AuditEntry{UserID: user.ID, Username: user.Username, Action: "auth login", Summary: summary})
			if method == auth.MethodRecovery {
				left := -1
				if st := opts.AppStore.Get(); st != nil {
					if n, err := st.RecoveryCodesLeft(r.Context(), user.ID); err == nil {
						left = n
					}
				}
				entry.Action, entry.Outcome = "auth 2fa recovery code", appstore.AuditOK
				entry.Summary = "a recovery code was used"
				if left >= 0 {
					entry.Summary += "; " + strconv.Itoa(left) + " left"
				}
				opts.audit.record(r, entry)
			}
			writeJSON(w, http.StatusOK, sessionUser(r.Context(), opts, user))
		case errors.As(err, &rl):
			// The wrong code that started the block was recorded; refusals during it aren't.
			factorFailure(w, err)
		case errors.Is(err, auth.ErrBadCode), errors.Is(err, auth.ErrCodeReused):
			entry.Summary = "wrong " + codeKind(method)
			if errors.Is(err, auth.ErrCodeReused) {
				entry.Summary = "authenticator code already used"
			}
			if errors.Is(err, auth.ErrLockedOut) {
				entry.Summary += "; blocked: too many wrong codes"
			}
			opts.audit.record(r, entry)
			factorFailure(w, err)
		case errors.Is(err, auth.ErrBadChallenge):
			errorJSON(w, http.StatusGone, "the sign-in took too long or failed too often; enter your password again")
		case errors.Is(err, auth.ErrNoStore):
			errorJSON(w, http.StatusServiceUnavailable, "the App Store isn't available")
		case errors.Is(err, auth.ErrUnavailable):
			errorJSON(w, http.StatusServiceUnavailable, unavailableMessage)
		default:
			opts.Logger.Error("second factor", "err", err)
			errorJSON(w, http.StatusServiceUnavailable, "the App Store isn't available")
		}
	})
}

func codeKind(m auth.FactorMethod) string {
	if m == auth.MethodRecovery {
		return "recovery code"
	}
	return "authenticator code"
}

type twoFactorJSON struct {
	Enabled bool `json:"enabled"`
	// RecoveryCodesLeft is how many unused recovery codes the user has.
	RecoveryCodesLeft int `json:"recoveryCodesLeft"`
	// Required says an admin's policy covers this user, so they can't turn it off.
	Required bool `json:"required"`
	// Available is false when Flowmon has no key to seal secrets with.
	Available bool `json:"available"`
	// Password says the account has a password; accounts without one sign in through
	// their provider and have nothing to protect.
	Password bool `json:"password"`
}

// registerTwoFactor adds the user's own two-factor settings, an admin's reset, and the
// policy.
func registerTwoFactor(rt *router, opts Options) {
	if opts.Auth == nil {
		return
	}
	serverError := func(w http.ResponseWriter, err error) {
		opts.Logger.Error("two-factor", "err", err)
		errorJSON(w, http.StatusInternalServerError, "that failed; see Flowmon's logs")
	}
	// own loads the session's user; it also refuses API tokens, which must not be able
	// to change how an account signs in.
	own := func(w http.ResponseWriter, r *http.Request, mutates bool) (*appstore.Store, appstore.User, bool) {
		p, _ := auth.PrincipalFrom(r.Context())
		if mutates && p.Token != nil {
			errorJSON(w, http.StatusForbidden, "two-factor settings can't be changed with an API token")
			return nil, appstore.User{}, false
		}
		st := appStoreFor(w, opts, "two-factor sign-in")
		if st == nil {
			return nil, appstore.User{}, false
		}
		u, err := st.UserByID(r.Context(), p.UserID)
		if err != nil {
			if errors.Is(err, appstore.ErrNotFound) {
				errorJSON(w, http.StatusUnauthorized, "unauthenticated")
			} else {
				serverError(w, err)
			}
			return nil, appstore.User{}, false
		}
		return st, u, true
	}
	failed := func(r *http.Request, u appstore.User, summary string) {
		opts.audit.record(r, appstore.AuditEntry{UserID: u.ID, Username: u.Username, Action: "auth 2fa failed", Outcome: appstore.AuditFailed, Summary: summary})
	}
	// handled answers errors every route here shares, and reports whether it did.
	handled := func(w http.ResponseWriter, err error) bool {
		switch {
		case err == nil:
			return false
		case factorFailure(w, err):
		case errors.Is(err, auth.ErrNoBox):
			errorJSON(w, http.StatusServiceUnavailable, twoFactorUnavailable)
		case errors.Is(err, auth.ErrNoSetup):
			errorJSON(w, http.StatusConflict, "start the setup first")
		case errors.Is(err, auth.ErrNoTwoFactor):
			errorJSON(w, http.StatusConflict, "two-factor sign-in isn't on")
		case errors.Is(err, appstore.ErrTwoFactorOn):
			errorJSON(w, http.StatusConflict, "two-factor sign-in is already on")
		case errors.Is(err, appstore.ErrNotFound):
			errorJSON(w, http.StatusNotFound, "no such user")
		default:
			serverError(w, err)
		}
		return true
	}

	rt.handle(auth.Read, "GET /api/me/2fa", func(w http.ResponseWriter, r *http.Request) {
		st, u, ok := own(w, r, false)
		if !ok {
			return
		}
		left := 0
		if u.TwoFactor {
			n, err := st.RecoveryCodesLeft(r.Context(), u.ID)
			if err != nil {
				serverError(w, err)
				return
			}
			left = n
		}
		writeJSON(w, http.StatusOK, twoFactorJSON{Enabled: u.TwoFactor, RecoveryCodesLeft: left, Required: opts.Auth.RequiredFor(r.Context(), u),
			Available: opts.Auth.CanSealSecrets(), Password: u.PasswordHash != ""})
	})

	rt.handle(auth.PreferencesWrite, "POST /api/me/2fa/setup", func(w http.ResponseWriter, r *http.Request) {
		_, u, ok := own(w, r, true)
		if !ok {
			return
		}
		if u.PasswordHash == "" {
			errorJSON(w, http.StatusConflict, "this account signs in through single sign-on, so there is no password to protect")
			return
		}
		secret, uri, err := opts.Auth.BeginSetup(r.Context(), u)
		if handled(w, err) {
			return
		}
		auditSet(r, "users", u.Username, "started two-factor setup")
		writeJSON(w, http.StatusOK, map[string]string{"secret": secret, "uri": uri})
	})

	rt.handle(auth.PreferencesWrite, "POST /api/me/2fa/enable", func(w http.ResponseWriter, r *http.Request) {
		_, u, ok := own(w, r, true)
		if !ok {
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		codes, err := opts.Auth.Enable(r.Context(), u, req.Code)
		if errors.Is(err, auth.ErrBadCode) {
			failed(r, u, "wrong code while turning on two-factor sign-in")
		}
		if handled(w, err) {
			return
		}
		auditSet(r, "users", u.Username, "two-factor sign-in turned on; "+strconv.Itoa(len(codes))+" recovery codes issued")
		writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
	})

	rt.handle(auth.PreferencesWrite, "POST /api/me/2fa/disable", func(w http.ResponseWriter, r *http.Request) {
		_, u, ok := own(w, r, true)
		if !ok {
			return
		}
		var req struct {
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if !u.TwoFactor {
			errorJSON(w, http.StatusConflict, "two-factor sign-in isn't on")
			return
		}
		if opts.Auth.RequiredFor(r.Context(), u) {
			errorJSON(w, http.StatusConflict, "an admin requires two-factor sign-in for your account")
			return
		}
		now := opts.Now()
		if allowed, wait := opts.Auth.UserLimiter.Reserve(u.Username, now); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			errorJSON(w, http.StatusTooManyRequests, "too many failed attempts; try again later")
			return
		}
		match, err := auth.VerifyPassword(u.PasswordHash, req.Password)
		if errors.Is(err, auth.ErrBusy) {
			opts.Auth.UserLimiter.Refund(u.Username, now)
			w.Header().Set("Retry-After", "1")
			errorJSON(w, http.StatusServiceUnavailable, busyMessage)
			return
		}
		if err != nil || !match {
			failed(r, u, "wrong password while turning off two-factor sign-in")
			errorJSON(w, http.StatusForbidden, "the password is wrong")
			return
		}
		opts.Auth.UserLimiter.Reset(u.Username)
		_, err = opts.Auth.CheckSecondFactor(r.Context(), u, req.Code)
		if errors.Is(err, auth.ErrBadCode) || errors.Is(err, auth.ErrCodeReused) {
			failed(r, u, "wrong code while turning off two-factor sign-in")
		}
		if handled(w, err) {
			return
		}
		if handled(w, opts.Auth.Disable(r.Context(), u.ID)) {
			return
		}
		auditSet(r, "users", u.Username, "two-factor sign-in turned off")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	rt.handle(auth.PreferencesWrite, "POST /api/me/2fa/recovery-codes", func(w http.ResponseWriter, r *http.Request) {
		_, u, ok := own(w, r, true)
		if !ok {
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if !u.TwoFactor {
			errorJSON(w, http.StatusConflict, "two-factor sign-in isn't on")
			return
		}
		_, err := opts.Auth.CheckSecondFactor(r.Context(), u, req.Code)
		if errors.Is(err, auth.ErrBadCode) || errors.Is(err, auth.ErrCodeReused) {
			failed(r, u, "wrong code while regenerating recovery codes")
		}
		if handled(w, err) {
			return
		}
		codes, err := opts.Auth.RegenerateRecoveryCodes(r.Context(), u)
		if handled(w, err) {
			return
		}
		auditSet(r, "users", u.Username, "recovery codes regenerated; the old ones no longer work")
		writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
	})

	rt.handle(auth.UsersAdmin, "DELETE /api/users/{id}/2fa", func(w http.ResponseWriter, r *http.Request) {
		st := appStoreFor(w, opts, "resetting two-factor sign-in")
		if st == nil {
			return
		}
		target, err := st.UserByID(r.Context(), r.PathValue("id"))
		if handled(w, err) {
			return
		}
		if !target.TwoFactor {
			errorJSON(w, http.StatusConflict, "that user hasn't turned on two-factor sign-in")
			return
		}
		if handled(w, opts.Auth.Reset(r.Context(), target.ID)) {
			return
		}
		auditSet(r, "users", target.Username, "two-factor sign-in reset by an admin; recovery codes removed; sessions ended")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	policy := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"require": opts.Auth.Policy(r.Context()), "available": opts.Auth.CanSealSecrets()})
	}
	rt.handle(auth.UsersAdmin, "GET /api/settings/two-factor", policy)
	rt.handle(auth.UsersAdmin, "PUT /api/settings/two-factor", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Require string `json:"require"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		p, err := auth.ParsePolicy(strings.TrimSpace(req.Require))
		if err != nil {
			errorJSON(w, http.StatusBadRequest, "require must be off, admins or all")
			return
		}
		if appStoreFor(w, opts, "saving the two-factor policy") == nil {
			return
		}
		before := opts.Auth.Policy(r.Context())
		if handled(w, opts.Auth.SetPolicy(r.Context(), p)) {
			return
		}
		auditSet(r, "settings", "two-factor", "require two-factor sign-in: "+string(before)+" → "+string(p))
		policy(w, r)
	})
}
