package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/sso"
)

// ssoCookie marks a session that came from single sign-on, so logging out of it also
// offers to end the provider's session. It carries no secret.
const ssoCookie = "flowmon_sso"

const ssoUnavailable = "single sign-on isn't available"

// ssoSettingsJSON is the Single sign-on settings page. The client secret is never sent.
type ssoSettingsJSON struct {
	Issuer          string   `json:"issuer"`
	ClientID        string   `json:"clientId"`
	ClientSecretSet bool     `json:"clientSecretSet"`
	Scopes          []string `json:"scopes"`
	GroupsClaim     string   `json:"groupsClaim"`
	AdminGroup      string   `json:"adminGroup"`
	OperatorGroup   string   `json:"operatorGroup"`
	ViewerGroup     string   `json:"viewerGroup"`
	CreateUsers     bool     `json:"createUsers"`
	ButtonLabel     string   `json:"buttonLabel"`
	// RedirectURL is what to register at the provider; empty until the Public URL is set.
	RedirectURL string `json:"redirectUrl"`
	Locked      bool   `json:"locked"`
	Env         string `json:"env"`
}

func registerSSO(public *http.ServeMux, rt *router, opts Options) {
	m := opts.SSO
	// pageError sends the browser back with a code, never a sentence: the page shows its
	// own sentence for the code, so a link can't put words on the login page.
	pageError := func(w http.ResponseWriter, r *http.Request, page string, err error) {
		var ue *sso.UserError
		code := "failed"
		if errors.As(err, &ue) {
			code = ue.Code
		}
		opts.Logger.Warn("single sign-on", "err", err)
		http.Redirect(w, r, m.AppURL(page)+"?sso_error="+url.QueryEscape(code), http.StatusFound)
	}

	public.HandleFunc("GET /api/auth/methods", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"password": true, "sso": map[string]any{"enabled": false}}
		if m != nil {
			if enabled, label := m.Methods(r.Context()); enabled {
				out["sso"] = map[string]any{"enabled": true, "label": label}
			}
		}
		writeJSON(w, http.StatusOK, out)
	})

	public.HandleFunc("GET /api/auth/oidc/start", func(w http.ResponseWriter, r *http.Request) {
		if m == nil || opts.Auth == nil {
			errorJSON(w, http.StatusNotFound, ssoUnavailable)
			return
		}
		to, err := m.Begin(r.Context(), w, r, sso.IntentLogin, "")
		if err != nil {
			pageError(w, r, "/login", err)
			return
		}
		http.Redirect(w, r, to, http.StatusFound)
	})

	public.HandleFunc("GET /api/auth/oidc/callback", func(w http.ResponseWriter, r *http.Request) {
		if m == nil || opts.Auth == nil {
			errorJSON(w, http.StatusNotFound, ssoUnavailable)
			return
		}
		current := ""
		if u, err := opts.Auth.Authenticate(r.Context(), r); err == nil {
			current = u.ID
		}
		out, err := m.Complete(r.Context(), w, r, current)
		if out.Intent == sso.IntentLink {
			if err != nil {
				pageError(w, r, "/profile", err)
				return
			}
			opts.audit.record(r, appstore.AuditEntry{UserID: out.User.ID, Username: out.User.Username, Action: "auth sso link",
				TargetKind: "users", Target: out.User.Username, Summary: "linked single sign-on"})
			http.Redirect(w, r, m.AppURL("/profile")+"?sso=linked", http.StatusFound)
			return
		}
		if err != nil {
			// Who was trying is only known when the provider got as far as naming them.
			opts.audit.record(r, appstore.AuditEntry{Username: out.User.Username, Action: "auth login", Outcome: appstore.AuditFailed, Summary: "single sign-on: " + ssoReason(err)})
			pageError(w, r, "/login", err)
			return
		}
		opts.Auth.Revoke(out.User.ID)
		if err := opts.Auth.StartSession(r.Context(), w, r, out.User); err != nil {
			pageError(w, r, "/login", err)
			return
		}
		opts.audit.record(r, appstore.AuditEntry{UserID: out.User.ID, Username: out.User.Username, Action: "auth login", Summary: "signed in with single sign-on"})
		if len(out.Changes) > 0 {
			opts.audit.record(r, appstore.AuditEntry{UserID: out.User.ID, Username: out.User.Username, Action: "auth sso account",
				TargetKind: "users", Target: out.User.Username, Summary: strings.Join(out.Changes, "; ")})
		}
		http.SetCookie(w, &http.Cookie{Name: ssoCookie, Value: "1", Path: "/", HttpOnly: true, Secure: opts.Auth.SecureCookie(r),
			SameSite: http.SameSiteLaxMode, Expires: opts.Now().Add(30 * 24 * time.Hour)})
		http.Redirect(w, r, m.AppURL("/"), http.StatusFound)
	})

	serverError := func(w http.ResponseWriter, err error) {
		opts.Logger.Error("single sign-on", "err", err)
		errorJSON(w, http.StatusInternalServerError, "that failed; see Flowmon's logs")
	}
	settingsJSON := func(ctx context.Context) (ssoSettingsJSON, error) {
		cfg, locked, err := m.Config(ctx)
		if err != nil {
			return ssoSettingsJSON{}, err
		}
		return ssoSettingsJSON{Issuer: cfg.Issuer, ClientID: cfg.ClientID, ClientSecretSet: cfg.ClientSecret != "", Scopes: cfg.Scopes,
			GroupsClaim: cfg.GroupsClaim, AdminGroup: cfg.AdminGroup, OperatorGroup: cfg.OperatorGroup, ViewerGroup: cfg.ViewerGroup,
			CreateUsers: cfg.CreateUsers, ButtonLabel: cfg.ButtonLabel, RedirectURL: m.RedirectURL(), Locked: locked, Env: "FLOWMON_OIDC_ISSUER"}, nil
	}

	rt.handle(auth.UsersAdmin, "GET /api/settings/sso", func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			errorJSON(w, http.StatusServiceUnavailable, ssoUnavailable)
			return
		}
		out, err := settingsJSON(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	rt.handle(auth.UsersAdmin, "PUT /api/settings/sso", func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			errorJSON(w, http.StatusServiceUnavailable, ssoUnavailable)
			return
		}
		var req struct {
			Issuer        *string   `json:"issuer"`
			ClientID      *string   `json:"clientId"`
			ClientSecret  *string   `json:"clientSecret"`
			Scopes        *[]string `json:"scopes"`
			GroupsClaim   *string   `json:"groupsClaim"`
			AdminGroup    *string   `json:"adminGroup"`
			OperatorGroup *string   `json:"operatorGroup"`
			ViewerGroup   *string   `json:"viewerGroup"`
			CreateUsers   *bool     `json:"createUsers"`
			ButtonLabel   *string   `json:"buttonLabel"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if appStoreFor(w, opts, "saving single sign-on") == nil {
			return
		}
		err := m.Save(r.Context(), sso.Update{Issuer: req.Issuer, ClientID: req.ClientID, ClientSecret: req.ClientSecret, Scopes: req.Scopes,
			GroupsClaim: req.GroupsClaim, AdminGroup: req.AdminGroup, OperatorGroup: req.OperatorGroup, ViewerGroup: req.ViewerGroup,
			CreateUsers: req.CreateUsers, ButtonLabel: req.ButtonLabel})
		switch {
		case errors.Is(err, sso.ErrLocked), errors.Is(err, sso.ErrInvalid):
			errorJSON(w, http.StatusBadRequest, err.Error())
			return
		case err != nil:
			serverError(w, err)
			return
		}
		out, err := settingsJSON(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})

	// The signed-in user's own link.
	rt.handle(auth.Read, "GET /api/me/sso", func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
			return
		}
		enabled, label := m.Methods(r.Context())
		out := map[string]any{"enabled": enabled, "label": label, "linked": false, "hasPassword": true}
		if enabled {
			if st := appStoreFor(w, opts, "your account"); st == nil {
				return
			} else if p, _ := auth.PrincipalFrom(r.Context()); p.UserID != "" {
				linked, err := m.Linked(r.Context(), st, p.UserID)
				if err != nil {
					serverError(w, err)
					return
				}
				u, err := st.UserByID(r.Context(), p.UserID)
				if err != nil {
					serverError(w, err)
					return
				}
				out["linked"], out["hasPassword"] = linked, u.PasswordHash != ""
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	rt.handle(auth.PreferencesWrite, "POST /api/me/sso/link", func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			errorJSON(w, http.StatusServiceUnavailable, ssoUnavailable)
			return
		}
		p, _ := auth.PrincipalFrom(r.Context())
		to, err := m.Begin(r.Context(), w, r, sso.IntentLink, p.UserID)
		var ue *sso.UserError
		switch {
		case errors.As(err, &ue):
			opts.Logger.Warn("single sign-on", "err", err)
			errorJSON(w, http.StatusBadRequest, ue.Msg)
		case err != nil:
			serverError(w, err)
		default:
			writeJSON(w, http.StatusOK, map[string]string{"url": to})
		}
	})
	rt.handle(auth.PreferencesWrite, "DELETE /api/me/sso", func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			errorJSON(w, http.StatusServiceUnavailable, ssoUnavailable)
			return
		}
		st := appStoreFor(w, opts, "your account")
		if st == nil {
			return
		}
		p, _ := auth.PrincipalFrom(r.Context())
		u, err := st.UserByID(r.Context(), p.UserID)
		if err != nil {
			serverError(w, err)
			return
		}
		if u.PasswordHash == "" {
			errorJSON(w, http.StatusConflict, "this account has no password, so unlinking would lock you out")
			return
		}
		if err := m.Unlink(r.Context(), st, p.UserID); err != nil {
			serverError(w, err)
			return
		}
		auditSet(r, "users", p.Username, "unlinked single sign-on")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
}

// signIns says how each user can sign in: "password", "sso" or "password+sso".
func signIns(ctx context.Context, st *appstore.Store, users []appstore.User) (map[string]string, error) {
	linked, err := st.IdentityUserIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(users))
	for _, u := range users {
		switch hasPassword := u.PasswordHash != ""; {
		case hasPassword && linked[u.ID]:
			out[u.ID] = "password+sso"
		case linked[u.ID]:
			out[u.ID] = "sso"
		default:
			out[u.ID] = "password"
		}
	}
	return out, nil
}

// ssoReason is why a single sign-on failed, in words safe to keep: the message meant
// for the user, or a generic one.
func ssoReason(err error) string {
	var ue *sso.UserError
	if errors.As(err, &ue) {
		return ue.Msg
	}
	return "the sign-in didn't work"
}
