// Package sso signs people in with the OpenID Connect provider they already run
// (Authentik, Authelia, Keycloak, Pocket ID, Zitadel, Google, ...). It speaks the
// authorization code flow with PKCE, maps provider groups to Flowmon roles, and links
// provider accounts to Flowmon users by (issuer, subject), never by email.
package sso

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/config"
)

// Config is the provider setup.
type Config struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
	// GroupsClaim names the ID token claim that lists the user's groups.
	GroupsClaim string
	// AdminGroup, OperatorGroup and ViewerGroup map groups to roles. When any is set,
	// the role is computed from the groups on every sign-in.
	AdminGroup, OperatorGroup, ViewerGroup string
	// CreateUsers makes a user at the first sign-in of an unknown subject.
	CreateUsers bool
	ButtonLabel string
}

// Defaults returns a Config with the defaults filled in.
func Defaults() Config {
	return Config{
		Scopes:      strings.Fields(config.DefaultOIDCScopes),
		GroupsClaim: config.DefaultOIDCGroupsClaim,
		ButtonLabel: config.DefaultOIDCButtonLabel,
	}
}

// FromEnv converts the environment's settings.
func FromEnv(o config.OIDC) Config {
	return Config{Issuer: o.Issuer, ClientID: o.ClientID, ClientSecret: o.ClientSecret, Scopes: o.Scopes,
		GroupsClaim: o.GroupsClaim, AdminGroup: o.AdminGroup, OperatorGroup: o.OperatorGroup, ViewerGroup: o.ViewerGroup,
		CreateUsers: o.CreateUsers, ButtonLabel: o.ButtonLabel}
}

// Configured reports whether sign-in can be offered.
func (c Config) Configured() bool { return c.Issuer != "" && c.ClientID != "" && c.ClientSecret != "" }

func (c Config) mapsGroups() bool {
	return c.AdminGroup != "" || c.OperatorGroup != "" || c.ViewerGroup != ""
}

// roleFor is the role the groups grant, the highest of the mapped ones; ok is false
// when none match.
func (c Config) roleFor(groups []string) (role auth.Role, ok bool) {
	in := func(g string) bool { return g != "" && slices.Contains(groups, g) }
	switch {
	case in(c.AdminGroup):
		return auth.RoleAdmin, true
	case in(c.OperatorGroup):
		return auth.RoleOperator, true
	case in(c.ViewerGroup):
		return auth.RoleViewer, true
	}
	return "", false
}

const keyConfig = "oidc_config"

// stored is Config as kept in the App Store settings table; the secret is sealed.
type stored struct {
	Issuer        string   `json:"issuer"`
	ClientID      string   `json:"clientId"`
	ClientSecret  string   `json:"clientSecret"`
	Scopes        []string `json:"scopes"`
	GroupsClaim   string   `json:"groupsClaim"`
	AdminGroup    string   `json:"adminGroup"`
	OperatorGroup string   `json:"operatorGroup"`
	ViewerGroup   string   `json:"viewerGroup"`
	CreateUsers   bool     `json:"createUsers"`
	ButtonLabel   string   `json:"buttonLabel"`
}

// Errors from saving the configuration.
var (
	ErrLocked  = errors.New("set by environment variables")
	ErrInvalid = errors.New("invalid single sign-on setting")
)

// Update is a change from the Settings page. A nil or empty ClientSecret keeps the
// stored one, as long as the Issuer stays the same.
type Update struct {
	Issuer, ClientID, ClientSecret *string
	Scopes                         *[]string
	GroupsClaim                    *string
	AdminGroup, OperatorGroup      *string
	ViewerGroup                    *string
	CreateUsers                    *bool
	ButtonLabel                    *string
}

// Config returns the configuration in effect and whether the environment sets (locks) it.
func (m *Manager) Config(ctx context.Context) (Config, bool, error) {
	if m.opts.Env != nil {
		return *m.opts.Env, true, nil
	}
	st := m.opts.Store()
	if st == nil {
		return Defaults(), false, nil
	}
	raw, err := st.Setting(ctx, keyConfig)
	if errors.Is(err, appstore.ErrNotFound) {
		return Defaults(), false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	var s stored
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return Config{}, false, fmt.Errorf("stored single sign-on settings: %w", err)
	}
	secret, err := m.opts.Box.Open(s.ClientSecret)
	if err != nil {
		return Config{}, false, fmt.Errorf("stored single sign-on client secret: %w", err)
	}
	return Config{Issuer: s.Issuer, ClientID: s.ClientID, ClientSecret: secret, Scopes: s.Scopes, GroupsClaim: s.GroupsClaim,
		AdminGroup: s.AdminGroup, OperatorGroup: s.OperatorGroup, ViewerGroup: s.ViewerGroup,
		CreateUsers: s.CreateUsers, ButtonLabel: s.ButtonLabel}, false, nil
}

// Save validates and stores a change from the Settings page.
func (m *Manager) Save(ctx context.Context, u Update) error {
	cfg, locked, err := m.Config(ctx)
	if err != nil {
		return err
	}
	if locked {
		return fmt.Errorf("single sign-on is %w (FLOWMON_OIDC_ISSUER)", ErrLocked)
	}
	st := m.opts.Store()
	if st == nil {
		return errors.New("the App Store isn't available")
	}
	trim := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	storedIssuer := cfg.Issuer
	trim(&cfg.Issuer, u.Issuer)
	trim(&cfg.ClientID, u.ClientID)
	trim(&cfg.GroupsClaim, u.GroupsClaim)
	trim(&cfg.AdminGroup, u.AdminGroup)
	trim(&cfg.OperatorGroup, u.OperatorGroup)
	trim(&cfg.ViewerGroup, u.ViewerGroup)
	trim(&cfg.ButtonLabel, u.ButtonLabel)
	if u.ClientSecret != nil && *u.ClientSecret != "" {
		cfg.ClientSecret = *u.ClientSecret
	} else if cfg.Issuer != storedIssuer && cfg.Issuer != "" && cfg.ClientSecret != "" {
		// The stored secret goes only to the provider it was entered for.
		return fmt.Errorf("%w: the issuer changed, so enter the client secret again", ErrInvalid)
	}
	if u.CreateUsers != nil {
		cfg.CreateUsers = *u.CreateUsers
	}
	if u.Scopes != nil {
		cfg.Scopes = nil
		for _, s := range *u.Scopes {
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(cfg.Scopes, s) {
				cfg.Scopes = append(cfg.Scopes, s)
			}
		}
	}
	d := Defaults()
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = d.Scopes
	}
	if !slices.Contains(cfg.Scopes, "openid") {
		cfg.Scopes = append([]string{"openid"}, cfg.Scopes...)
	}
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = d.GroupsClaim
	}
	if cfg.ButtonLabel == "" {
		cfg.ButtonLabel = d.ButtonLabel
	}
	if cfg.Issuer != "" {
		iu, err := url.Parse(cfg.Issuer)
		if err != nil || (iu.Scheme != "http" && iu.Scheme != "https") || iu.Host == "" || iu.RawQuery != "" || iu.Fragment != "" {
			return fmt.Errorf("%w: the issuer URL must be an absolute http or https address", ErrInvalid)
		}
		if cfg.ClientID == "" || cfg.ClientSecret == "" {
			return fmt.Errorf("%w: a client ID and a client secret are needed", ErrInvalid)
		}
		if _, err := m.provider(ctx, cfg.Issuer); err != nil {
			m.opts.Logger.Warn("single sign-on discovery failed on save", "issuer", cfg.Issuer, "err", err)
			return fmt.Errorf("%w: Flowmon couldn't read the provider's discovery document at %s/.well-known/openid-configuration", ErrInvalid, strings.TrimRight(cfg.Issuer, "/"))
		}
	}
	sealed, err := m.opts.Box.Seal(cfg.ClientSecret)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(stored{Issuer: cfg.Issuer, ClientID: cfg.ClientID, ClientSecret: sealed, Scopes: cfg.Scopes,
		GroupsClaim: cfg.GroupsClaim, AdminGroup: cfg.AdminGroup, OperatorGroup: cfg.OperatorGroup, ViewerGroup: cfg.ViewerGroup,
		CreateUsers: cfg.CreateUsers, ButtonLabel: cfg.ButtonLabel})
	if err != nil {
		return err
	}
	return st.SetSetting(ctx, keyConfig, string(raw), m.opts.Now())
}

// Methods says whether the login page offers single sign-on, and what the button says.
func (m *Manager) Methods(ctx context.Context) (enabled bool, label string) {
	cfg, _, err := m.Config(ctx)
	if err != nil {
		m.opts.Logger.Error("reading single sign-on settings", "err", err)
		return false, ""
	}
	return cfg.Configured(), cfg.ButtonLabel
}

// RedirectURL is where the provider sends people back to; empty without a Public URL.
func (m *Manager) RedirectURL() string {
	if base := m.opts.PublicURL(); base != "" {
		return base + "/api/auth/oidc/callback"
	}
	return ""
}

// AppURL is the address of a page of Flowmon (a path starting with a slash) under the
// Public URL.
func (m *Manager) AppURL(path string) string { return m.opts.PublicURL() + path }
