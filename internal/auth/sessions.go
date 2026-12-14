package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/secret"
)

// CookieName is the session cookie.
const CookieName = "flowmon_session"

// SecureCookies says when the session cookie gets the Secure attribute.
type SecureCookies string

// Secure cookie modes. Auto sets Secure whenever the browser used HTTPS, directly or
// through a trusted proxy.
const (
	SecureAuto   SecureCookies = "auto"
	SecureAlways SecureCookies = "always"
	SecureNever  SecureCookies = "never"
)

// Options configure a Manager.
type Options struct {
	// TTL is how long a session lasts without use; each use extends it.
	TTL           time.Duration
	Proxies       Proxies
	SecureCookies SecureCookies
	// CacheTTL keeps recently checked sessions valid in memory without asking the App
	// Store again.
	CacheTTL time.Duration
	// OutageGrace keeps sessions confirmed this recently valid while the App Store is
	// unavailable, so an outage doesn't log everyone out. 0 means an hour.
	OutageGrace time.Duration
	// Available reports whether the App Store answers; nil means it always does.
	Available func() bool
	Now       func() time.Time
	// Box seals two-factor secrets; without it two-factor sign-in can't be set up.
	Box *secret.Box
}

// Manager issues and checks sessions.
type Manager struct {
	opts  Options
	store func() *appstore.Store

	mu    sync.Mutex
	cache map[string]cached
	// touched is when each API token's last use was written.
	touched map[string]time.Time
	// pending holds password logins waiting for their second factor, by token hash.
	pending  map[string]*pendingLogin
	policy   Policy
	policyAt time.Time

	// IPLimiter limits failed logins per client source.
	IPLimiter *Limiter
	// AccountSourceLimiter limits wrong passwords per account and client source, so one
	// source can't use up an account's budget alone. AccountLimiter limits them per
	// account, wherever they come from. UnknownLimiter stands in for AccountLimiter on
	// usernames that don't exist, so they are refused just like real ones.
	AccountSourceLimiter *Limiter
	AccountLimiter       *Limiter
	UnknownLimiter       *Limiter
	// TokenLimiter limits failed API token attempts per client source.
	TokenLimiter *Limiter
	// TwoFactorLimiter limits wrong second factors per user ID, wherever they come from.
	TwoFactorLimiter *Limiter
}

type cached struct {
	user    appstore.User
	checked time.Time
}

// NewManager returns a Manager. store returns the App Store, or nil before setup.
func NewManager(store func() *appstore.Store, opts Options) *Manager {
	if opts.TTL <= 0 {
		opts.TTL = 30 * 24 * time.Hour
	}
	if opts.CacheTTL <= 0 {
		opts.CacheTTL = time.Minute
	}
	if opts.OutageGrace <= 0 {
		opts.OutageGrace = time.Hour
	}
	if opts.Available == nil {
		opts.Available = func() bool { return true }
	}
	if opts.SecureCookies == "" {
		opts.SecureCookies = SecureAuto
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Manager{
		opts: opts, store: store, cache: map[string]cached{}, touched: map[string]time.Time{},
		pending:              map[string]*pendingLogin{},
		IPLimiter:            NewLimiter(10, 15*time.Minute),
		AccountSourceLimiter: NewLimiter(5, 15*time.Minute),
		AccountLimiter:       NewLimiter(50, 15*time.Minute),
		UnknownLimiter:       NewLimiter(50, 15*time.Minute),
		TokenLimiter:         NewLimiter(10, 15*time.Minute),
		TwoFactorLimiter:     NewLimiter(5, 15*time.Minute),
	}
}

// Proxies returns the trusted proxy configuration.
func (m *Manager) Proxies() Proxies { return m.opts.Proxies }

// Source is the key the request's client is limited under; see SourceKey.
func (m *Manager) Source(r *http.Request) string { return SourceKey(m.opts.Proxies.ClientIP(r)) }

// accountLimits are the limits a password for an account is held to, tried from src.
// A username that doesn't exist (userID "") gets limits of the same size, keyed by
// name, so it is refused exactly when a real one would be.
func (m *Manager) accountLimits(src, userID, username string) []limit {
	if userID == "" {
		name := UsernameKey(username)
		return []limit{{m.AccountSourceLimiter, "name:" + name + "@" + src}, {m.UnknownLimiter, name}}
	}
	return []limit{{m.AccountSourceLimiter, "id:" + userID + "@" + src}, {m.AccountLimiter, userID}}
}

// Errors from Login and Authenticate.
var (
	ErrBadCredentials = errors.New("auth: wrong username or password")
	ErrRateLimited    = errors.New("auth: too many failed logins")
	ErrNoStore        = errors.New("auth: the App Store isn't available")
	ErrNoSession      = errors.New("auth: not logged in")
	// ErrUnavailable means the App Store is set up but not answering.
	ErrUnavailable = errors.New("auth: the App Store is unavailable")
	// ErrLockedOut is joined to a failure that used up the last attempt allowed, so the
	// lockout can be recorded once rather than with every refusal that follows.
	ErrLockedOut = errors.New("auth: no attempts left")
)

// RateLimitError says how long to wait.
type RateLimitError struct{ RetryAfter time.Duration }

func (e RateLimitError) Error() string { return ErrRateLimited.Error() }
func (e RateLimitError) Unwrap() error { return ErrRateLimited }

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Login checks credentials, and on success creates a session and sets its cookie. A
// user with two-factor sign-in gets no session: the error is SecondFactorRequired,
// with the user, and CompleteLogin starts the session once the code is right.
func (m *Manager) Login(ctx context.Context, w http.ResponseWriter, r *http.Request, username, password string) (appstore.User, error) {
	a := attempt{now: m.opts.Now()}
	src := m.Source(r)
	if err := a.reserve(limit{m.IPLimiter, src}); err != nil {
		return appstore.User{}, err
	}
	// An attempt that wasn't decided either way doesn't count.
	undecided := func(err error) (appstore.User, error) {
		a.refund()
		return appstore.User{}, err
	}
	store := m.store()
	if store == nil {
		return undecided(ErrNoStore)
	}
	if !m.opts.Available() {
		return undecided(ErrUnavailable)
	}
	user, err := store.UserByUsername(ctx, username)
	if err != nil && !errors.Is(err, appstore.ErrNotFound) {
		return undecided(fmt.Errorf("%w: %w", ErrUnavailable, err))
	}
	known := err == nil
	if err := a.reserve(m.accountLimits(src, user.ID, username)...); err != nil {
		return appstore.User{}, err
	}

	hash := user.PasswordHash
	if !known || hash == "" || user.Disabled {
		hash = dummyHash // same work as a real check
	}
	match, verr := VerifyPassword(hash, password)
	if errors.Is(verr, ErrBusy) {
		return undecided(ErrBusy)
	}
	if !known || verr != nil || !match || user.Disabled || user.PasswordHash == "" {
		// The reservations stand as the failures.
		if a.spent() {
			return appstore.User{}, fmt.Errorf("%w; %w", ErrBadCredentials, ErrLockedOut)
		}
		return appstore.User{}, ErrBadCredentials
	}
	a.succeeded()
	if user.TwoFactor {
		return user, SecondFactorRequired{Challenge: m.beginPending(user.ID), ExpiresIn: PendingTTL}
	}
	if err := store.RecordLogin(ctx, user.ID, a.now); err != nil {
		return appstore.User{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	user.LastLoginAt = a.now
	return user, m.StartSession(ctx, w, r, user)
}

// CheckPassword checks the password of a signed-in user, such as before a change to
// their account, against the same limits a login for that account is held to. It
// returns nil, ErrBadCredentials, ErrBusy (not counted) or a RateLimitError.
func (m *Manager) CheckPassword(r *http.Request, user appstore.User, password string) error {
	a := attempt{now: m.opts.Now()}
	if err := a.reserve(m.accountLimits(m.Source(r), user.ID, user.Username)...); err != nil {
		return err
	}
	match, err := VerifyPassword(user.PasswordHash, password)
	switch {
	case errors.Is(err, ErrBusy):
		a.refund()
		return ErrBusy
	case err != nil || !match:
		return ErrBadCredentials
	}
	a.succeeded()
	return nil
}

// spent reports whether key has no attempts left on l.
func spent(l *Limiter, key string, now time.Time) bool {
	ok, _ := l.Allowed(key, now)
	return !ok
}

// StartSession creates a session for user and sets its cookie.
func (m *Manager) StartSession(ctx context.Context, w http.ResponseWriter, r *http.Request, user appstore.User) error {
	store := m.store()
	if store == nil {
		return ErrNoStore
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := m.opts.Now()
	ua := r.UserAgent()
	if len(ua) > 256 {
		ua = ua[:256]
	}
	if err := store.CreateSession(ctx, appstore.Session{
		TokenHash: hashToken(token), UserID: user.ID, CreatedAt: now, ExpiresAt: now.Add(m.opts.TTL), LastSeenAt: now,
		ClientIP: m.opts.Proxies.ClientIP(r).String(), UserAgent: ua,
	}); err != nil {
		return err
	}
	http.SetCookie(w, m.cookie(r, token, now.Add(m.opts.TTL)))
	return nil
}

// SecureCookie says whether a cookie set in response to r gets the Secure attribute.
func (m *Manager) SecureCookie(r *http.Request) bool {
	return m.opts.SecureCookies == SecureAlways || (m.opts.SecureCookies == SecureAuto && m.opts.Proxies.IsHTTPS(r))
}

func (m *Manager) cookie(r *http.Request, value string, expires time.Time) *http.Cookie {
	secure := m.SecureCookie(r)
	c := &http.Cookie{Name: CookieName, Value: value, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode}
	if value == "" {
		c.MaxAge = -1
	} else {
		c.Expires = expires
	}
	return c
}

// Authenticate returns the user of the request's session. Recently confirmed sessions
// are served from memory, which also bridges short App Store outages.
func (m *Manager) Authenticate(ctx context.Context, r *http.Request) (appstore.User, error) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		if m.store() == nil {
			return appstore.User{}, ErrNoStore
		}
		return appstore.User{}, ErrNoSession
	}
	key := hashToken(c.Value)
	now := m.opts.Now()

	m.mu.Lock()
	hit, ok := m.cache[key]
	m.mu.Unlock()
	if ok && now.Sub(hit.checked) < m.opts.CacheTTL {
		return hit.user, nil
	}

	store := m.store()
	if store == nil {
		return appstore.User{}, ErrNoStore
	}
	// During an outage, a session confirmed recently stays valid from memory.
	outage := func(err error) (appstore.User, error) {
		if ok && now.Sub(hit.checked) < m.opts.OutageGrace {
			return hit.user, nil
		}
		return appstore.User{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !m.opts.Available() {
		return outage(errors.New("not answering"))
	}
	sess, err := store.SessionByTokenHash(ctx, key, now)
	if errors.Is(err, appstore.ErrNotFound) {
		m.forget(key)
		return appstore.User{}, ErrNoSession
	}
	if err != nil {
		return outage(err)
	}
	user, err := store.UserByID(ctx, sess.UserID)
	if errors.Is(err, appstore.ErrNotFound) {
		m.forget(key)
		return appstore.User{}, ErrNoSession
	}
	if err != nil {
		return outage(err)
	}
	if user.Disabled {
		return appstore.User{}, ErrNoSession
	}
	// Extend the session at most once per cache period, not on every request.
	_ = store.TouchSession(ctx, key, now, now.Add(m.opts.TTL))

	m.mu.Lock()
	if len(m.cache) > 1000 {
		m.cache = map[string]cached{}
	}
	m.cache[key] = cached{user: user, checked: now}
	m.mu.Unlock()
	return user, nil
}

func (m *Manager) forget(key string) {
	m.mu.Lock()
	delete(m.cache, key)
	m.mu.Unlock()
}

// Revoke drops every cached session of a user, so a changed role, a disabled account
// or a new password takes effect on their next request instead of when the cache
// expires. The App Store must already have ended or changed their sessions.
func (m *Manager) Revoke(userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, c := range m.cache {
		if c.user.ID == userID {
			delete(m.cache, key)
		}
	}
}

// TokenHash returns the key of the request's session, or "" without a cookie.
func (m *Manager) TokenHash(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return ""
	}
	return hashToken(c.Value)
}

// EndSession ends the session with the given token hash.
func (m *Manager) EndSession(ctx context.Context, tokenHash string) error {
	m.forget(tokenHash)
	if store := m.store(); store != nil {
		return store.DeleteSession(ctx, tokenHash)
	}
	return ErrNoStore
}

// EndOtherSessions ends all of a user's sessions but one.
func (m *Manager) EndOtherSessions(ctx context.Context, userID, keepTokenHash string) error {
	store := m.store()
	if store == nil {
		return ErrNoStore
	}
	if err := store.DeleteOtherSessions(ctx, userID, keepTokenHash); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, c := range m.cache {
		if c.user.ID == userID && key != keepTokenHash {
			delete(m.cache, key)
		}
	}
	return nil
}

// SessionID is the opaque name the browser uses for a session. It is derived one way
// from the token hash, so it can't be used to sign in or to find the token.
func SessionID(tokenHash string) string {
	sum := sha256.Sum256([]byte("flowmon session id:" + tokenHash))
	return hex.EncodeToString(sum[:8])
}

// Logout ends the request's session and clears the cookie.
func (m *Manager) Logout(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	http.SetCookie(w, m.cookie(r, "", time.Time{}))
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	key := hashToken(c.Value)
	m.forget(key)
	if store := m.store(); store != nil {
		return store.DeleteSession(ctx, key)
	}
	return nil
}
