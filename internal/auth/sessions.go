package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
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
	// revokes counts the times sessions were dropped from cache because they ended or
	// their user changed. A session read from the App Store is cached only when it is the
	// same after as before, so what was read before a change doesn't outlive it.
	revokes uint64
	// touched is when each API token's last use was written.
	touched map[string]time.Time
	// pending holds password logins waiting for their second factor, by token hash.
	pending  map[string]*pendingLogin
	policy   Policy
	policyAt time.Time

	// IPLimiter limits failed logins per client source.
	IPLimiter *Limiter
	// AccountSourceLimiter limits wrong passwords per username and client source, so one
	// source can't use up an account's budget alone. AccountLimiter limits them per
	// username, wherever they come from. Both count a username the same way whether or
	// not its account exists. A flood of made-up usernames can push per-source counts out
	// of AccountSourceLimiter, but AccountLimiter never drops a count: see accountBucket.
	AccountSourceLimiter *Limiter
	AccountLimiter       *Limiter
	// DeviceLimiter limits wrong passwords per device cookie. A request with a valid
	// device cookie for the account is held to it instead of the two limits above.
	// Like any Limiter it counts at most MaxKeys cookies: once full, counting a new
	// cookie drops a random one, whose count then starts again.
	DeviceLimiter *Limiter
	// bucketKey keys the hash that picks a username's AccountLimiter bucket.
	bucketKey []byte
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
	bucketKey := make([]byte, 32)
	_, _ = rand.Read(bucketKey)
	return &Manager{
		opts: opts, store: store, cache: map[string]cached{}, touched: map[string]time.Time{},
		pending:              map[string]*pendingLogin{},
		IPLimiter:            NewLimiter(10, 15*time.Minute),
		AccountSourceLimiter: NewLimiter(5, 15*time.Minute),
		AccountLimiter:       NewLimiter(50, 15*time.Minute),
		DeviceLimiter:        NewLimiter(5, 15*time.Minute),
		bucketKey:            bucketKey,
		TokenLimiter:         NewLimiter(10, 15*time.Minute),
		TwoFactorLimiter:     NewLimiter(5, 15*time.Minute),
	}
}

// Proxies returns the trusted proxy configuration.
func (m *Manager) Proxies() Proxies { return m.opts.Proxies }

// Source is the key the request's client is limited under; see SourceKey.
func (m *Manager) Source(r *http.Request) string { return SourceKey(m.opts.Proxies.ClientIP(r)) }

// accountLimits are the limits a password for username is held to, tried from src.
// They don't depend on whether the account exists, so a made-up username is refused
// exactly when a real one would be.
func (m *Manager) accountLimits(src, username string) []limit {
	name := UsernameKey(username)
	return []limit{{m.AccountSourceLimiter, name + "@" + src}, {m.AccountLimiter, m.accountBucket(name)}}
}

// accountBucket is the key name is counted under on AccountLimiter: one of its MaxKeys
// buckets, picked by a hash keyed per process. The limiter never holds more keys than
// that, so it never drops a count, and a name's count can't tell whether its account
// exists. Names that share a bucket share a count.
func (m *Manager) accountBucket(name string) string {
	mac := hmac.New(sha256.New, m.bucketKey)
	mac.Write([]byte(name))
	n := binary.BigEndian.Uint64(mac.Sum(nil))
	return strconv.FormatUint(n%uint64(m.AccountLimiter.MaxKeys), 10)
}

// reservePassword counts a password attempt for an account against its limits. A
// request carrying the account's device cookie is counted on that cookie instead, so
// wrong passwords from elsewhere can't lock out a browser the account signed in from
// before. Once the cookie's tries are used up, it is counted like any other request.
func (m *Manager) reservePassword(a *attempt, r *http.Request, src string, user appstore.User, username string) error {
	if nonce, ok := m.deviceNonce(r, user, a.now); ok && a.tryReserve(limit{m.DeviceLimiter, nonce}) {
		return nil
	}
	return a.reserve(m.accountLimits(src, username)...)
}

// Errors from Login and Authenticate.
var (
	ErrBadCredentials = errors.New("auth: wrong username or password")
	ErrRateLimited    = errors.New("auth: too many failed logins")
	ErrAccountChanged = errors.New("auth: the account changed during the sign-in")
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
	if err := m.reservePassword(&a, r, src, user, username); err != nil {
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
		// The device cookie waits for the second factor: see CompleteLogin.
		return user, SecondFactorRequired{Challenge: m.beginPending(user.ID, passwordStamp(user.PasswordHash)), ExpiresIn: PendingTTL}
	}
	if err := store.RecordLogin(ctx, user.ID, a.now); err != nil {
		return appstore.User{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	user.LastLoginAt = a.now
	if err := m.StartSession(ctx, w, r, user); errors.Is(err, ErrAccountChanged) {
		return appstore.User{}, ErrBadCredentials // as if the change had come first
	} else if err != nil {
		return user, err
	}
	m.rememberDevice(w, r, user.ID, passwordStamp(user.PasswordHash), a.now)
	return user, nil
}

// CheckPassword checks the password of a signed-in user, such as before a change to
// their account, against the same limits a login for that account is held to, device
// cookie included. It returns nil, ErrBadCredentials, ErrBusy (not counted) or a
// RateLimitError.
func (m *Manager) CheckPassword(r *http.Request, user appstore.User, password string) error {
	a := attempt{now: m.opts.Now()}
	if err := m.reservePassword(&a, r, m.Source(r), user, user.Username); err != nil {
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

// StartSession creates a session for user and sets its cookie. It fails with
// ErrAccountChanged if the account isn't the one that was read into user any more.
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
	}, user.PasswordHash); errors.Is(err, appstore.ErrNotFound) {
		return ErrAccountChanged
	} else if err != nil {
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
	revokes := m.revokes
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
		m.forget(key)
		return appstore.User{}, ErrNoSession
	}
	// Extend the session at most once per cache period, not on every request.
	_ = store.TouchSession(ctx, key, now, now.Add(m.opts.TTL))

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.revokes != revokes {
		return user, nil // the next request reads it again
	}
	if len(m.cache) > 1000 {
		m.cache = map[string]cached{}
	}
	m.cache[key] = cached{user: user, checked: now}
	return user, nil
}

// forget drops a session the App Store was just found not to have. It isn't counted in
// revokes, or requests with made-up cookies would keep real sessions out of the cache.
func (m *Manager) forget(key string) {
	m.mu.Lock()
	delete(m.cache, key)
	m.mu.Unlock()
}

// revoke drops the cached sessions ended says have ended. The App Store must already have
// ended or changed them: a request reading it before that is kept from caching what it read.
func (m *Manager) revoke(ended func(key, userID string) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revokes++
	for key, c := range m.cache {
		if ended(key, c.user.ID) {
			delete(m.cache, key)
		}
	}
}

// Revoke drops every cached session of a user, so a changed role, a disabled account
// or a new password takes effect on their next request instead of when the cache
// expires. The App Store must already have ended or changed their sessions. A sign-in of
// theirs that waits for its second factor ends too.
func (m *Manager) Revoke(userID string) {
	m.revoke(func(_, id string) bool { return id == userID })
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, p := range m.pending {
		if p.userID == userID {
			delete(m.pending, key)
		}
	}
}

// WatchInterval is how often Watch looks for sessions that ended elsewhere.
const WatchInterval = 5 * time.Second

// Watch drops cached sessions that something else ended in the App Store, every interval
// until ctx is done. `flowmon admin reset-password` and reset-2fa run in a process of
// their own, so nothing calls Revoke for them.
func (m *Manager) Watch(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.dropEnded(ctx)
		}
	}
}

// dropEnded asks the App Store which sessions it has and drops the others from the cache.
// While it doesn't answer they stay, as they do in Authenticate.
func (m *Manager) dropEnded(ctx context.Context) {
	m.mu.Lock()
	n := len(m.cache)
	m.mu.Unlock()
	store := m.store()
	if n == 0 || store == nil || !m.opts.Available() {
		return
	}
	live, err := store.SessionHashes(ctx)
	if err != nil {
		return
	}
	m.revoke(func(key, _ string) bool { return !live[key] })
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
	// After the App Store ended it, and also when it couldn't: this server's memory at
	// least no longer vouches for it.
	defer m.revoke(func(key, _ string) bool { return key == tokenHash })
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
	m.revoke(func(key, id string) bool { return id == userID && key != keepTokenHash })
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
	if err := m.EndSession(ctx, hashToken(c.Value)); !errors.Is(err, ErrNoStore) {
		return err
	}
	return nil
}
