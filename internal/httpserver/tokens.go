package httpserver

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
)

// tokenExpiries are the lifetimes a new token can have; 0 means it never expires.
var tokenExpiries = map[string]time.Duration{
	"30d":   30 * 24 * time.Hour,
	"90d":   90 * 24 * time.Hour,
	"365d":  365 * 24 * time.Hour,
	"never": 0,
}

// maxTokenName bounds a token's name, in characters.
const maxTokenName = 64

// tokenJSON is a token as the Profile and Users pages show it. It never carries the
// token itself.
type tokenJSON struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Prefix      string            `json:"prefix"`
	Permissions []auth.Permission `json:"permissions"`
	CreatedAt   time.Time         `json:"createdAt"`
	ExpiresAt   *time.Time        `json:"expiresAt"`
	LastUsedAt  *time.Time        `json:"lastUsedAt"`
	LastUsedIP  string            `json:"lastUsedIp"`
}

func toTokenJSON(t appstore.APIToken) tokenJSON {
	out := tokenJSON{ID: t.ID, Name: t.Name, Prefix: t.Prefix, Permissions: auth.TokenPermissions(t.Permissions),
		CreatedAt: t.CreatedAt, LastUsedIP: t.LastUsedIP}
	if !t.ExpiresAt.IsZero() {
		out.ExpiresAt = &t.ExpiresAt
	}
	if !t.LastUsedAt.IsZero() {
		out.LastUsedAt = &t.LastUsedAt
	}
	return out
}

func tokensJSON(list []appstore.APIToken) map[string][]tokenJSON {
	out := make([]tokenJSON, len(list))
	for i, t := range list {
		out[i] = toTokenJSON(t)
	}
	return map[string][]tokenJSON{"tokens": out}
}

// registerTokens adds personal API tokens: a user's own, and an admin's view of
// everyone's.
func registerTokens(rt *router, opts Options) {
	if opts.Auth == nil {
		return
	}
	serverError := func(w http.ResponseWriter, err error) {
		opts.Logger.Error("api tokens", "err", err)
		errorJSON(w, http.StatusInternalServerError, "that failed; see Flowmon's logs")
	}
	// revoke deletes a user's token, answering the request itself.
	revoke := func(w http.ResponseWriter, r *http.Request, userID string) {
		st := appStoreFor(w, opts, "revoking a token")
		if st == nil {
			return
		}
		var name string
		if list, err := st.ListAPITokens(r.Context(), userID); err == nil {
			for _, t := range list {
				if t.ID == r.PathValue("tokenId") {
					name = t.Name
				}
			}
		}
		err := st.DeleteAPIToken(r.Context(), userID, r.PathValue("tokenId"))
		switch {
		case errors.Is(err, appstore.ErrNotFound):
			errorJSON(w, http.StatusNotFound, "no such token")
		case err != nil:
			serverError(w, err)
		default:
			owner := userID
			if u, err := st.UserByID(r.Context(), userID); err == nil {
				owner = u.Username
			}
			auditSet(r, "tokens", name, "revoked token "+strconv.Quote(name)+" of "+owner+" (id "+r.PathValue("tokenId")+")")
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		}
	}

	rt.handle(auth.Read, "GET /api/me/tokens", func(w http.ResponseWriter, r *http.Request) {
		st := appStoreFor(w, opts, "listing tokens")
		if st == nil {
			return
		}
		p, _ := auth.PrincipalFrom(r.Context())
		list, err := st.ListAPITokens(r.Context(), p.UserID)
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, tokensJSON(list))
	})

	rt.handle(auth.PreferencesWrite, "POST /api/me/tokens", func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		if p.Token != nil {
			errorJSON(w, http.StatusForbidden, "a token can't create tokens; sign in to Flowmon to make one")
			return
		}
		var req struct {
			Name        string   `json:"name"`
			Expiry      string   `json:"expiry"`
			Permissions []string `json:"permissions"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		name := strings.TrimSpace(req.Name)
		if n := utf8.RuneCountInString(name); n == 0 || n > maxTokenName {
			errorJSON(w, http.StatusBadRequest, "name must be 1–64 characters")
			return
		}
		ttl, ok := tokenExpiries[req.Expiry]
		if !ok {
			errorJSON(w, http.StatusBadRequest, "expiry must be 30d, 90d, 365d or never")
			return
		}
		var perms []auth.Permission
		for _, s := range req.Permissions {
			if perm := auth.Permission(s); !slices.Contains(perms, perm) {
				perms = append(perms, perm)
			}
		}
		st := appStoreFor(w, opts, "creating a token")
		if st == nil {
			return
		}
		// The owner's role now, not the one the session was opened with.
		u, err := st.UserByID(r.Context(), p.UserID)
		if err != nil {
			serverError(w, err)
			return
		}
		secret, rec, err := opts.Auth.IssueToken(r.Context(), u.ID, principalOf(u).Role, name, perms, ttl)
		switch {
		case errors.Is(err, auth.ErrTokenPermissions):
			errorJSON(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), "auth: "))
		case err != nil:
			serverError(w, err)
		default:
			expiry := "never expires"
			if !rec.ExpiresAt.IsZero() {
				expiry = "expires " + rec.ExpiresAt.Format("2006-01-02")
			}
			auditSet(r, "tokens", name, "created token "+strconv.Quote(name)+" for "+u.Username+" with "+strings.Join(req.Permissions, ", ")+"; "+expiry)
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusCreated, map[string]any{"token": toTokenJSON(rec), "secret": secret})
		}
	})

	rt.handle(auth.PreferencesWrite, "DELETE /api/me/tokens/{tokenId}", func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		revoke(w, r, p.UserID)
	})

	rt.handle(auth.UsersAdmin, "GET /api/users/{id}/tokens", func(w http.ResponseWriter, r *http.Request) {
		st := appStoreFor(w, opts, "listing tokens")
		if st == nil {
			return
		}
		if _, err := st.UserByID(r.Context(), r.PathValue("id")); errors.Is(err, appstore.ErrNotFound) {
			errorJSON(w, http.StatusNotFound, "no such user")
			return
		} else if err != nil {
			serverError(w, err)
			return
		}
		list, err := st.ListAPITokens(r.Context(), r.PathValue("id"))
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, tokensJSON(list))
	})

	rt.handle(auth.UsersAdmin, "DELETE /api/users/{id}/tokens/{tokenId}", func(w http.ResponseWriter, r *http.Request) {
		revoke(w, r, r.PathValue("id"))
	})
}
