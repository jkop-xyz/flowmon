package httpserver

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
)

type profileJSON struct {
	Username    string            `json:"username"`
	Role        auth.Role         `json:"role"`
	Permissions []auth.Permission `json:"permissions"`
	Email       string            `json:"email"`
	LastLoginAt *time.Time        `json:"lastLoginAt"`
	CreatedAt   time.Time         `json:"createdAt"`
}

type sessionJSON struct {
	ID         string    `json:"id"`
	Browser    string    `json:"browser"`
	ClientIP   string    `json:"clientIp"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	Current    bool      `json:"current"`
}

// validEmail accepts a plain address like someone@example.org, not a name plus address.
func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || len(s) > 254 {
		return false
	}
	_, domain, _ := strings.Cut(s, "@")
	return strings.Contains(domain, ".")
}

// registerMe adds the logged-in user's own account: profile, email, password and sessions.
func registerMe(rt *router, opts Options) {
	if opts.Auth == nil {
		return
	}
	// own loads the session's user, answering the request itself when it can't.
	own := func(w http.ResponseWriter, r *http.Request) (*appstore.Store, appstore.User, bool) {
		st := appStoreFor(w, opts, "your account")
		if st == nil {
			return nil, appstore.User{}, false
		}
		p, _ := auth.PrincipalFrom(r.Context())
		u, err := st.UserByID(r.Context(), p.UserID)
		if err != nil {
			if errors.Is(err, appstore.ErrNotFound) {
				errorJSON(w, http.StatusUnauthorized, "unauthenticated")
			} else {
				opts.Logger.Error("profile", "err", err)
				errorJSON(w, http.StatusInternalServerError, "that failed; see Flowmon's logs")
			}
			return nil, appstore.User{}, false
		}
		return st, u, true
	}
	serverError := func(w http.ResponseWriter, err error) {
		opts.Logger.Error("profile", "err", err)
		errorJSON(w, http.StatusInternalServerError, "that failed; see Flowmon's logs")
	}
	profile := func(u appstore.User) profileJSON {
		p := principalOf(u)
		out := profileJSON{Username: p.Username, Role: p.Role, Permissions: p.Role.Permissions(), Email: u.Email, CreatedAt: u.CreatedAt}
		if !u.LastLoginAt.IsZero() {
			out.LastLoginAt = &u.LastLoginAt
		}
		return out
	}

	rt.handle(auth.Read, "GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		if _, u, ok := own(w, r); ok {
			writeJSON(w, http.StatusOK, map[string]profileJSON{"profile": profile(u)})
		}
	})

	rt.handle(auth.PreferencesWrite, "PUT /api/me", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email string `json:"email"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		email := strings.TrimSpace(req.Email)
		if email != "" && !validEmail(email) {
			errorJSON(w, http.StatusBadRequest, "that doesn't look like an email address")
			return
		}
		st, u, ok := own(w, r)
		if !ok {
			return
		}
		if err := st.SetEmail(r.Context(), u.ID, email); err != nil {
			serverError(w, err)
			return
		}
		u.Email = email
		syncNotificationUsers(r.Context(), opts)
		writeJSON(w, http.StatusOK, map[string]profileJSON{"profile": profile(u)})
	})

	// The one route a user with a one-time password may call. An admin whose account has no
	// password (it signs in through single sign-on) sets the first one here, with no current
	// password to give; anyone else without one asks an admin.
	rt.handle(auth.PreferencesWrite, changePasswordPattern, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CurrentPassword string `json:"currentPassword"`
			NewPassword     string `json:"newPassword"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		st, u, ok := own(w, r)
		if !ok {
			return
		}
		first := u.PasswordHash == ""
		if first {
			if p, _ := auth.PrincipalFrom(r.Context()); !p.Can(auth.UsersAdmin) {
				errorJSON(w, http.StatusConflict, "this account has no password; an admin can give it one on the Users page")
				return
			}
		} else if err := opts.Auth.CheckPassword(r, u, req.CurrentPassword); err != nil {
			passwordRefused(w, err, "the current password is wrong")
			return
		}
		hash, err := auth.HashPassword(req.NewPassword)
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := st.SetPassword(r.Context(), u.ID, hash); err != nil {
			serverError(w, err)
			return
		}
		opts.Auth.Revoke(u.ID)
		done := "password changed; other sessions ended"
		if first {
			done = "first password set; other sessions ended"
		}
		auditSet(r, "users", u.Username, done)
		// Every session ended, this one too; give the browser a fresh one.
		u.MustChangePassword = false
		if err := opts.Auth.StartSession(r.Context(), w, r, u); err != nil {
			serverError(w, err)
			return
		}
		// The new password ended every device cookie, this browser's too; give it a new one.
		u.PasswordHash = hash
		opts.Auth.RememberDevice(w, r, u)
		writeJSON(w, http.StatusOK, sessionUser(r.Context(), opts, u))
	})

	rt.handle(auth.Read, "GET /api/me/sessions", func(w http.ResponseWriter, r *http.Request) {
		st, u, ok := own(w, r)
		if !ok {
			return
		}
		sessions, err := st.UserSessions(r.Context(), u.ID, opts.Now())
		if err != nil {
			serverError(w, err)
			return
		}
		current := opts.Auth.TokenHash(r)
		out := make([]sessionJSON, len(sessions))
		for i, s := range sessions {
			out[i] = sessionJSON{ID: auth.SessionID(s.TokenHash), Browser: browserName(s.UserAgent), ClientIP: s.ClientIP,
				CreatedAt: s.CreatedAt, LastSeenAt: s.LastSeenAt, Current: s.TokenHash == current}
		}
		writeJSON(w, http.StatusOK, map[string][]sessionJSON{"sessions": out})
	})

	rt.handle(auth.PreferencesWrite, "DELETE /api/me/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, u, ok := own(w, r)
		if !ok {
			return
		}
		sessions, err := st.UserSessions(r.Context(), u.ID, opts.Now())
		if err != nil {
			serverError(w, err)
			return
		}
		current := opts.Auth.TokenHash(r)
		for _, s := range sessions {
			if auth.SessionID(s.TokenHash) != r.PathValue("id") {
				continue
			}
			if s.TokenHash == current {
				errorJSON(w, http.StatusConflict, "this is the session you're using; sign out instead")
				return
			}
			if err := opts.Auth.EndSession(r.Context(), s.TokenHash); err != nil {
				serverError(w, err)
				return
			}
			auditSet(r, "sessions", u.Username, "ended a session of "+browserName(s.UserAgent)+" from "+s.ClientIP)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		errorJSON(w, http.StatusNotFound, "no such session")
	})

	rt.handle(auth.PreferencesWrite, "DELETE /api/me/sessions", func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		if err := opts.Auth.EndOtherSessions(r.Context(), p.UserID, opts.Auth.TokenHash(r)); err != nil {
			serverError(w, err)
			return
		}
		auditSet(r, "sessions", p.Username, "ended all other sessions")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
}
