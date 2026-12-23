package httpserver

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
)

// appStoreFor returns the usable App Store, or answers 503 itself.
func appStoreFor(w http.ResponseWriter, opts Options, doing string) *appstore.Store {
	if opts.AppStore != nil && opts.AppStore.Health().Available {
		if st := opts.AppStore.Get(); st != nil {
			return st
		}
	}
	errorJSON(w, http.StatusServiceUnavailable, "the App Store is unavailable, so "+doing+" isn't possible right now")
	return nil
}

// accountJSON is a user as the Users page shows them.
type accountJSON struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	Role               string     `json:"role"`
	SignIn             string     `json:"signIn"`
	Email              string     `json:"email,omitempty"`
	Disabled           bool       `json:"disabled"`
	MustChangePassword bool       `json:"mustChangePassword"`
	LastLoginAt        *time.Time `json:"lastLoginAt"`
	CreatedAt          time.Time  `json:"createdAt"`
	// TokenCount is how many unexpired API tokens the user has.
	TokenCount int `json:"tokenCount"`
	// TwoFactor says the user has turned on two-factor sign-in.
	TwoFactor bool `json:"twoFactor"`
}

func toAccountJSON(u appstore.User, signIn string) accountJSON {
	a := accountJSON{ID: u.ID, Username: u.Username, Role: u.Role, SignIn: signIn, Email: u.Email, Disabled: u.Disabled,
		MustChangePassword: u.MustChangePassword, TwoFactor: u.TwoFactor, CreatedAt: u.CreatedAt}
	if !u.LastLoginAt.IsZero() {
		a.LastLoginAt = &u.LastLoginAt
	}
	return a
}

// registerUsers adds user administration. Everything here needs users:admin.
func registerUsers(rt *router, opts Options) {
	if opts.Auth == nil {
		return
	}
	fail := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, appstore.ErrNotFound):
			errorJSON(w, http.StatusNotFound, "no such user")
		case errors.Is(err, appstore.ErrLastAdmin):
			errorJSON(w, http.StatusConflict, "that would leave no active admin")
		case errors.Is(err, appstore.ErrExists):
			errorJSON(w, http.StatusConflict, "that username is taken")
		case errors.Is(err, auth.ErrWeakPassword):
			errorJSON(w, http.StatusBadRequest, err.Error())
		default:
			opts.Logger.Error("users", "err", err)
			errorJSON(w, http.StatusInternalServerError, "that failed; see Flowmon's logs")
		}
	}

	rt.handle(auth.UsersAdmin, "GET /api/users", func(w http.ResponseWriter, r *http.Request) {
		st := appStoreFor(w, opts, "listing users")
		if st == nil {
			return
		}
		users, err := st.ListUsers(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		counts, err := st.APITokenCounts(r.Context(), opts.Now())
		if err != nil {
			fail(w, err)
			return
		}
		ways, err := signIns(r.Context(), st, users)
		if err != nil {
			fail(w, err)
			return
		}
		out := make([]accountJSON, len(users))
		for i, u := range users {
			out[i] = toAccountJSON(u, ways[u.ID])
			out[i].TokenCount = counts[u.ID]
		}
		writeJSON(w, http.StatusOK, map[string][]accountJSON{"users": out})
	})

	rt.handle(auth.UsersAdmin, "POST /api/users", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Username string `json:"username"`
			Role     string `json:"role"`
			Password string `json:"password"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		username := strings.TrimSpace(req.Username)
		if !auth.ValidUsername(username) {
			errorJSON(w, http.StatusBadRequest, "username must be 1–64 letters, digits, dots, dashes or underscores")
			return
		}
		role, err := auth.ParseRole(req.Role)
		if err != nil {
			errorJSON(w, http.StatusBadRequest, "role must be admin, operator or viewer")
			return
		}
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			fail(w, err)
			return
		}
		st := appStoreFor(w, opts, "adding a user")
		if st == nil {
			return
		}
		u, err := st.CreateUserOneTime(r.Context(), username, hash, string(role), true, opts.Now())
		if err != nil {
			fail(w, err)
			return
		}
		auditSet(r, "users", u.Username, "created with role "+string(role)+" and a one-time password")
		syncNotificationUsers(r.Context(), opts)
		writeJSON(w, http.StatusCreated, map[string]accountJSON{"user": toAccountJSON(u, "password")})
	})

	rt.handle(auth.UsersAdmin, "PUT /api/users/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Role     *string `json:"role"`
			Disabled *bool   `json:"disabled"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if req.Role != nil {
			if _, err := auth.ParseRole(*req.Role); err != nil {
				errorJSON(w, http.StatusBadRequest, "role must be admin, operator or viewer")
				return
			}
		}
		st := appStoreFor(w, opts, "changing a user")
		if st == nil {
			return
		}
		id := r.PathValue("id")
		before, err := st.UserByID(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		if err := st.UpdateUser(r.Context(), id, appstore.UserChange{Role: req.Role, Disabled: req.Disabled}); err != nil {
			fail(w, err)
			return
		}
		var changes []string
		if req.Role != nil && *req.Role != before.Role {
			changes = append(changes, "role: "+before.Role+" → "+*req.Role)
		}
		if req.Disabled != nil && *req.Disabled != before.Disabled {
			changes = append(changes, "disabled: "+strconv.FormatBool(before.Disabled)+" → "+strconv.FormatBool(*req.Disabled))
		}
		auditSet(r, "users", before.Username, strings.Join(changes, "; "))
		opts.Auth.Revoke(id)
		// A disabled user stops getting messages as soon as this returns.
		syncNotificationUsers(r.Context(), opts)
		u, err := st.UserByID(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		ways, err := signIns(r.Context(), st, []appstore.User{u})
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]accountJSON{"user": toAccountJSON(u, ways[u.ID])})
	})

	rt.handle(auth.UsersAdmin, "POST /api/users/{id}/password", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Password string `json:"password"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		id := r.PathValue("id")
		// It would end the session that shows the one-time password.
		if p, _ := auth.PrincipalFrom(r.Context()); p.UserID == id {
			errorJSON(w, http.StatusConflict, "you can't reset your own password; change it on your Profile")
			return
		}
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			fail(w, err)
			return
		}
		st := appStoreFor(w, opts, "resetting a password")
		if st == nil {
			return
		}
		target, err := st.UserByID(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		if err := st.SetOneTimePassword(r.Context(), id, hash); err != nil {
			fail(w, err)
			return
		}
		auditSet(r, "users", target.Username, "password reset to a one-time password; sessions ended")
		opts.Auth.Revoke(id)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	rt.handle(auth.UsersAdmin, "DELETE /api/users/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if p, _ := auth.PrincipalFrom(r.Context()); p.UserID == id {
			errorJSON(w, http.StatusConflict, "you can't delete your own account")
			return
		}
		st := appStoreFor(w, opts, "deleting a user")
		if st == nil {
			return
		}
		target, err := st.UserByID(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		if err := st.DeleteUser(r.Context(), id); err != nil {
			fail(w, err)
			return
		}
		auditSet(r, "users", target.Username, "deleted")
		opts.Auth.Revoke(id)
		syncNotificationUsers(r.Context(), opts)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
}
