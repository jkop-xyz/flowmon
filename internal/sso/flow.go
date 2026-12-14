package sso

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/secret"
)

// StateCookie holds the sealed state of a sign-in in progress.
const StateCookie = "flowmon_oidc"

const (
	statePath    = "/api/auth/oidc"
	stateTTL     = 10 * time.Minute
	providerTTL  = time.Hour
	httpTimeout  = 15 * time.Second
	maxUsernames = 50
)

// Intent says what a flow is for.
type Intent string

// Intents.
const (
	IntentLogin Intent = "login"
	IntentLink  Intent = "link"
)

// Options configure a Manager.
type Options struct {
	// Env, when set, is the configuration; it locks the settings in the UI.
	Env *Config
	// Store returns the usable App Store, or nil.
	Store func() *appstore.Store
	Box   *secret.Box
	// PublicURL returns the Public URL setting, without a trailing slash.
	PublicURL func() string
	// Secure says whether a cookie set in response to r gets the Secure attribute.
	Secure     func(r *http.Request) bool
	HTTPClient *http.Client
	Now        func() time.Time
	Logger     *slog.Logger
}

// Manager runs the sign-in flows.
type Manager struct {
	opts Options

	mu       sync.Mutex
	provided *provided
}

type provided struct {
	issuer     string
	provider   *oidc.Provider
	endSession string
	at         time.Time
}

// New returns a Manager.
func New(opts Options) *Manager {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: httpTimeout}
	}
	if opts.Secure == nil {
		opts.Secure = func(*http.Request) bool { return false }
	}
	if opts.PublicURL == nil {
		opts.PublicURL = func() string { return "" }
	}
	if opts.Store == nil {
		opts.Store = func() *appstore.Store { return nil }
	}
	return &Manager{opts: opts}
}

// UserError is a failure the person signing in is told about. Code names it to the
// browser, which shows its own fixed sentence for each code; Msg is that sentence, for
// the audit log and API answers. Cause goes to the log only.
type UserError struct {
	Code  string
	Msg   string
	Cause error
}

func (e *UserError) Error() string {
	if e.Cause != nil {
		return e.Msg + ": " + e.Cause.Error()
	}
	return e.Msg
}
func (e *UserError) Unwrap() error { return e.Cause }

func refuse(code string, cause error) *UserError { return &UserError{code, messages[code], cause} }

// Reasons a sign-in is refused, as the codes the browser is sent.
const (
	reasonNotConfigured   = "not_configured"
	reasonNoPublicURL     = "no_public_url"
	reasonProvider        = "provider_unreachable"
	reasonProviderRefused = "provider_refused"
	reasonFailed          = "failed"
	reasonNotAdded        = "not_added"
	reasonNoGroup         = "no_group"
	reasonDisabled        = "disabled"
	reasonLastAdmin       = "last_admin"
	reasonStore           = "store_unavailable"
	reasonTaken           = "already_taken"
	reasonLinked          = "already_linked"
	reasonSignInFirst     = "sign_in_first"
)

// messages are the sentences shown to people for each reason. web/src/lib/sso.ts
// keeps the same ones.
var messages = map[string]string{
	reasonNotConfigured:   "Single sign-on isn't set up.",
	reasonNoPublicURL:     "Single sign-on needs the Public URL to be set in Settings.",
	reasonProvider:        "Couldn't reach the identity provider. Try again in a moment.",
	reasonProviderRefused: "The identity provider didn't sign you in.",
	reasonFailed:          "The sign-in didn't work. Try again.",
	reasonNotAdded:        "Ask an admin to add you.",
	reasonNoGroup:         "Your account isn't in a group that may use Flowmon.",
	reasonDisabled:        "This account is disabled.",
	reasonLastAdmin:       "Signing you in would demote the last admin. Ask another admin to change the groups first.",
	reasonStore:           "Flowmon can't check accounts right now because the App Store isn't answering.",
	reasonTaken:           "That single sign-on account is already linked to another user.",
	reasonLinked:          "Your account is already linked to a single sign-on account. Unlink it first.",
	reasonSignInFirst:     "Sign in to Flowmon first, then link your account from your profile.",
}

func (m *Manager) ctx(ctx context.Context) context.Context {
	return oidc.ClientContext(ctx, m.opts.HTTPClient)
}

// provider returns the discovered provider for issuer, cached for an hour.
func (m *Manager) provider(ctx context.Context, issuer string) (*provided, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.provided; p != nil && p.issuer == issuer && m.opts.Now().Sub(p.at) < providerTTL {
		return p, nil
	}
	prov, err := oidc.NewProvider(m.ctx(ctx), issuer)
	if err != nil {
		return nil, err
	}
	var doc struct {
		EndSession string `json:"end_session_endpoint"`
	}
	_ = prov.Claims(&doc)
	m.opts.Logger.Debug("OIDC provider discovered", "issuer", issuer, "end_session", doc.EndSession != "")
	m.provided = &provided{issuer: issuer, provider: prov, endSession: doc.EndSession, at: m.opts.Now()}
	return m.provided, nil
}

func (m *Manager) oauth(cfg Config, p *provided) *oauth2.Config {
	return &oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Endpoint: p.provider.Endpoint(),
		RedirectURL: m.RedirectURL(), Scopes: cfg.Scopes}
}

// usable returns the configuration when sign-in can run.
func (m *Manager) usable(ctx context.Context) (Config, *UserError) {
	cfg, _, err := m.Config(ctx)
	if err != nil {
		return Config{}, refuse(reasonStore, err)
	}
	if !cfg.Configured() {
		return Config{}, refuse(reasonNotConfigured, nil)
	}
	if m.RedirectURL() == "" {
		return Config{}, refuse(reasonNoPublicURL, nil)
	}
	return cfg, nil
}

// flowState is what the state cookie carries.
type flowState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Intent   Intent `json:"i"`
	// UserID is the user a link flow was started by.
	UserID  string `json:"u,omitempty"`
	Expires int64  `json:"e"`
}

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Begin starts a flow: it sets the state cookie on w and returns the provider URL to
// send the browser to. userID is the signed-in user for a link flow.
func (m *Manager) Begin(ctx context.Context, w http.ResponseWriter, r *http.Request, intent Intent, userID string) (string, error) {
	cfg, uerr := m.usable(ctx)
	if uerr != nil {
		return "", uerr
	}
	p, err := m.provider(ctx, cfg.Issuer)
	if err != nil {
		return "", refuse(reasonProvider, err)
	}
	m.opts.Logger.Debug("OIDC sign-in started", "intent", string(intent), "issuer", cfg.Issuer, "scopes", len(cfg.Scopes))
	st := flowState{State: random(), Nonce: random(), Verifier: oauth2.GenerateVerifier(), Intent: intent, UserID: userID,
		Expires: m.opts.Now().Add(stateTTL).Unix()}
	raw, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	sealed, err := m.opts.Box.Seal(string(raw))
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{Name: StateCookie, Value: sealed, Path: statePath, MaxAge: int(stateTTL.Seconds()),
		HttpOnly: true, Secure: m.opts.Secure(r), SameSite: http.SameSiteLaxMode})
	return m.oauth(cfg, p).AuthCodeURL(st.State, oauth2.S256ChallengeOption(st.Verifier), oidc.Nonce(st.Nonce)), nil
}

// Outcome is a finished flow.
type Outcome struct {
	User   appstore.User
	Intent Intent
	// Changes lists what the sign-in changed about the account, for the audit log:
	// that it was created, or that its role followed the provider's groups.
	Changes []string
}

func (m *Manager) clearState(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: StateCookie, Value: "", Path: statePath, MaxAge: -1,
		HttpOnly: true, Secure: m.opts.Secure(r), SameSite: http.SameSiteLaxMode})
}

func (m *Manager) readState(r *http.Request) (flowState, error) {
	c, err := r.Cookie(StateCookie)
	if err != nil {
		return flowState{}, errors.New("no sign-in in progress")
	}
	plain, err := m.opts.Box.Open(c.Value)
	if err != nil {
		return flowState{}, err
	}
	var st flowState
	if err := json.Unmarshal([]byte(plain), &st); err != nil {
		return flowState{}, err
	}
	if m.opts.Now().Unix() > st.Expires {
		return flowState{}, errors.New("the sign-in took too long")
	}
	return st, nil
}

// Complete finishes the flow a provider redirected back from. currentUserID is the
// user signed in to Flowmon right now, "" when nobody is. Any error is a *UserError.
func (m *Manager) Complete(ctx context.Context, w http.ResponseWriter, r *http.Request, currentUserID string) (Outcome, error) {
	m.clearState(w, r)
	st, err := m.readState(r)
	if err != nil {
		return Outcome{}, refuse(reasonFailed, fmt.Errorf("state cookie: %w", err))
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		return Outcome{}, refuse(reasonFailed, errors.New("state does not match"))
	}
	if e := q.Get("error"); e != "" {
		return Outcome{}, refuse(reasonProviderRefused, fmt.Errorf("provider returned %q: %s", e, q.Get("error_description")))
	}
	if q.Get("code") == "" {
		return Outcome{}, refuse(reasonFailed, errors.New("no authorization code"))
	}
	cfg, uerr := m.usable(ctx)
	if uerr != nil {
		return Outcome{}, uerr
	}
	p, err := m.provider(ctx, cfg.Issuer)
	if err != nil {
		return Outcome{}, refuse(reasonProvider, err)
	}
	m.opts.Logger.Debug("OIDC callback received", "intent", string(st.Intent), "issuer", cfg.Issuer)
	tok, err := m.oauth(cfg, p).Exchange(m.ctx(ctx), q.Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return Outcome{}, refuse(reasonFailed, fmt.Errorf("exchanging the code: %w", err))
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		return Outcome{}, refuse(reasonFailed, errors.New("the provider returned no ID token"))
	}
	idt, err := p.provider.Verifier(&oidc.Config{ClientID: cfg.ClientID, Now: m.opts.Now}).Verify(m.ctx(ctx), rawID)
	if err != nil {
		return Outcome{}, refuse(reasonFailed, fmt.Errorf("verifying the ID token: %w", err))
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(st.Nonce)) != 1 {
		return Outcome{}, refuse(reasonFailed, errors.New("nonce does not match"))
	}
	m.opts.Logger.Debug("OIDC code exchanged and ID verified", "issuer", cfg.Issuer)
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		return Outcome{}, refuse(reasonFailed, err)
	}
	who := identity{subject: idt.Subject, claims: claims}
	m.opts.Logger.Debug("OIDC claims read", "claims", len(claims), "groups", len(who.groups(cfg.GroupsClaim)))
	if who.subject == "" {
		return Outcome{}, refuse(reasonFailed, errors.New("the ID token has no subject"))
	}
	store := m.opts.Store()
	if store == nil {
		return Outcome{}, refuse(reasonStore, nil)
	}
	switch st.Intent {
	case IntentLink:
		if st.UserID == "" || st.UserID != currentUserID {
			return Outcome{}, refuse(reasonSignInFirst, errors.New("link flow without the user's session"))
		}
		u, err := m.link(ctx, store, cfg, who, st.UserID)
		return Outcome{User: u, Intent: IntentLink}, err
	default:
		u, changes, err := m.login(ctx, store, cfg, who)
		return Outcome{User: u, Intent: IntentLogin, Changes: changes}, err
	}
}

// identity is what the ID token says about the person.
type identity struct {
	subject string
	claims  map[string]any
}

func (i identity) str(name string) string {
	s, _ := i.claims[name].(string)
	return strings.TrimSpace(s)
}

// groups reads the groups claim: a list of strings, or one string.
func (i identity) groups(claim string) []string {
	switch v := i.claims[claim].(type) {
	case []any:
		var out []string
		for _, g := range v {
			if s, ok := g.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return []string{v}
	}
	return nil
}

func storeFailure(err error) *UserError { return refuse(reasonStore, err) }

func (m *Manager) login(ctx context.Context, store *appstore.Store, cfg Config, who identity) (appstore.User, []string, error) {
	now := m.opts.Now()
	var changes []string
	u, err := store.UserByIdentity(ctx, cfg.Issuer, who.subject)
	if errors.Is(err, appstore.ErrNotFound) {
		if !cfg.CreateUsers {
			return appstore.User{}, nil, refuse(reasonNotAdded, nil)
		}
		role := auth.RoleViewer
		if cfg.mapsGroups() {
			var ok bool
			if role, ok = cfg.roleFor(who.groups(cfg.GroupsClaim)); !ok {
				return appstore.User{}, nil, refuse(reasonNoGroup, nil)
			}
		}
		if u, err = m.create(ctx, store, cfg, who, role); err != nil {
			return appstore.User{}, nil, err
		}
		changes = append(changes, "account created with role "+u.Role)
	} else if err != nil {
		return appstore.User{}, nil, storeFailure(err)
	}
	if u.Disabled {
		return appstore.User{}, nil, refuse(reasonDisabled, nil)
	}
	if cfg.mapsGroups() {
		role, ok := cfg.roleFor(who.groups(cfg.GroupsClaim))
		if !ok {
			return appstore.User{}, nil, refuse(reasonNoGroup, nil)
		}
		if string(role) != u.Role {
			r := string(role)
			err := store.UpdateUser(ctx, u.ID, appstore.UserChange{Role: &r})
			switch {
			case errors.Is(err, appstore.ErrLastAdmin):
				return appstore.User{}, nil, refuse(reasonLastAdmin, err)
			case err != nil:
				return appstore.User{}, nil, storeFailure(err)
			}
			changes = append(changes, "role: "+u.Role+" → "+r)
			u.Role = r
		}
	}
	if err := store.RecordLogin(ctx, u.ID, now); err != nil {
		return appstore.User{}, nil, storeFailure(err)
	}
	u.LastLoginAt = now
	return u, changes, nil
}

// create makes the user for a first sign-in, with a free username.
func (m *Manager) create(ctx context.Context, store *appstore.Store, cfg Config, who identity, role auth.Role) (appstore.User, error) {
	base := usernameBase(who.str("preferred_username"), who.str("email"))
	for i := 1; i <= maxUsernames; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		u, err := store.CreateUserWithIdentity(ctx, name, string(role), cfg.Issuer, who.subject, m.opts.Now())
		if err == nil {
			m.opts.Logger.Info("single sign-on created a user", "username", u.Username, "role", role)
			return u, nil
		}
		if !errors.Is(err, appstore.ErrExists) {
			return appstore.User{}, storeFailure(err)
		}
		// Either the name is taken, or a parallel request linked this very login.
		if u, err := store.UserByIdentity(ctx, cfg.Issuer, who.subject); err == nil {
			return u, nil
		}
	}
	return appstore.User{}, refuse(reasonFailed, errors.New("no free username"))
}

// usernameBase makes a valid username from the provider's preferred_username, else the
// local part of the email address.
func usernameBase(preferred, email string) string {
	s := preferred
	if s == "" {
		s, _, _ = strings.Cut(email, "@")
	}
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if len(out) > 56 {
		out = out[:56]
	}
	if out == "" {
		out = "user"
	}
	return out
}

func (m *Manager) link(ctx context.Context, store *appstore.Store, cfg Config, who identity, userID string) (appstore.User, error) {
	if cfg.mapsGroups() {
		if _, ok := cfg.roleFor(who.groups(cfg.GroupsClaim)); !ok {
			return appstore.User{}, refuse(reasonNoGroup, nil)
		}
	}
	u, err := store.UserByID(ctx, userID)
	if err != nil {
		return appstore.User{}, storeFailure(err)
	}
	if owner, err := store.UserByIdentity(ctx, cfg.Issuer, who.subject); err == nil {
		if owner.ID == userID {
			return u, nil
		}
		return appstore.User{}, refuse(reasonTaken, nil)
	} else if !errors.Is(err, appstore.ErrNotFound) {
		return appstore.User{}, storeFailure(err)
	}
	if has, err := store.HasIdentity(ctx, userID, cfg.Issuer); err != nil {
		return appstore.User{}, storeFailure(err)
	} else if has {
		return appstore.User{}, refuse(reasonLinked, nil)
	}
	if err := store.AddIdentity(ctx, cfg.Issuer, who.subject, userID, m.opts.Now()); err != nil {
		if errors.Is(err, appstore.ErrExists) {
			return appstore.User{}, refuse(reasonTaken, err)
		}
		return appstore.User{}, storeFailure(err)
	}
	return u, nil
}

// Unlink removes the user's single sign-on login.
func (m *Manager) Unlink(ctx context.Context, store *appstore.Store, userID string) error {
	cfg, _, err := m.Config(ctx)
	if err != nil {
		return err
	}
	return store.DeleteIdentities(ctx, userID, cfg.Issuer)
}

// Linked reports whether the user has a single sign-on login linked.
func (m *Manager) Linked(ctx context.Context, store *appstore.Store, userID string) (bool, error) {
	cfg, _, err := m.Config(ctx)
	if err != nil || cfg.Issuer == "" {
		return false, err
	}
	return store.HasIdentity(ctx, userID, cfg.Issuer)
}

// EndSessionURL is where to send the browser to sign out of the provider too, or ""
// when it doesn't support RP-initiated logout.
func (m *Manager) EndSessionURL(ctx context.Context) string {
	cfg, _, err := m.Config(ctx)
	if err != nil || !cfg.Configured() {
		return ""
	}
	p, err := m.provider(ctx, cfg.Issuer)
	if err != nil || p.endSession == "" {
		return ""
	}
	u, err := url.Parse(p.endSession)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("client_id", cfg.ClientID)
	u.RawQuery = q.Encode()
	return u.String()
}
