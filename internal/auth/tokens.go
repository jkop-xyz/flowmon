package auth

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
)

// TokenPrefix starts every personal API token, so a leaked one is easy to spot.
const TokenPrefix = "fmt_"

// tokenTouchEvery limits how often a token's last use is written.
const tokenTouchEvery = time.Minute

// Errors from the token functions.
var (
	// ErrBadToken means the token is unknown, expired, or its owner is disabled.
	ErrBadToken = errors.New("auth: invalid API token")
	// ErrTokenPermissions means a token asked for more than its owner's role grants.
	ErrTokenPermissions = errors.New("auth: a token can't hold permissions its owner lacks")
)

// IsTokenBearer reports whether an Authorization header value carries a personal API
// token, as opposed to some other bearer secret such as FLOWMON_BACKUP_TOKEN.
func IsTokenBearer(header string) bool {
	b, ok := strings.CutPrefix(header, "Bearer ")
	return ok && strings.HasPrefix(b, TokenPrefix)
}

// newToken returns a random token: fmt_ and 32 random bytes in lowercase base32.
func newToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	enc := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	return TokenPrefix + strings.ToLower(enc), nil
}

// joinPermissions is the comma-separated form kept in the App Store.
func joinPermissions(perms []Permission) string {
	s := make([]string, len(perms))
	for i, p := range perms {
		s[i] = string(p)
	}
	return strings.Join(s, ",")
}

// TokenPermissions reads the permissions stored with a token.
func TokenPermissions(stored string) []Permission {
	var out []Permission
	for _, s := range strings.Split(stored, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, Permission(s))
		}
	}
	return out
}

// IssueToken creates a token for the user holding perms, and returns it together with
// its stored record. The token is returned only here; the App Store keeps its hash.
// ttl 0 means the token never expires. perms must be a non-empty subset of what role
// grants.
func (m *Manager) IssueToken(ctx context.Context, userID string, role Role, name string, perms []Permission, ttl time.Duration) (string, appstore.APIToken, error) {
	if len(perms) == 0 {
		return "", appstore.APIToken{}, fmt.Errorf("%w: pick at least one", ErrTokenPermissions)
	}
	for _, p := range perms {
		if !role.Can(p) {
			return "", appstore.APIToken{}, fmt.Errorf("%w: %s", ErrTokenPermissions, p)
		}
	}
	store := m.store()
	if store == nil {
		return "", appstore.APIToken{}, ErrNoStore
	}
	token, err := newToken()
	if err != nil {
		return "", appstore.APIToken{}, err
	}
	now := m.opts.Now()
	rec := appstore.APIToken{UserID: userID, Name: name, TokenHash: hashToken(token), Prefix: token[:8],
		Permissions: joinPermissions(perms), CreatedAt: now}
	if ttl > 0 {
		rec.ExpiresAt = now.Add(ttl)
	}
	rec, err = store.CreateAPIToken(ctx, rec)
	return token, rec, err
}

// AuthenticateToken checks a personal API token and returns its owner and what it
// grants. Unlike sessions it always asks the App Store, never a cache, so a revoked or
// expired token stops working at once. Failed attempts count against the client
// source.
func (m *Manager) AuthenticateToken(ctx context.Context, r *http.Request, token string) (appstore.User, TokenGrant, error) {
	now := m.opts.Now()
	src := m.Source(r)
	if ok, wait := m.TokenLimiter.Allowed(src, now); !ok {
		return appstore.User{}, TokenGrant{}, RateLimitError{wait}
	}
	store := m.store()
	if store == nil {
		return appstore.User{}, TokenGrant{}, ErrNoStore
	}
	if !m.opts.Available() {
		return appstore.User{}, TokenGrant{}, fmt.Errorf("%w: not answering", ErrUnavailable)
	}
	bad := func() (appstore.User, TokenGrant, error) {
		m.TokenLimiter.Fail(src, now)
		return appstore.User{}, TokenGrant{}, ErrBadToken
	}
	if !strings.HasPrefix(token, TokenPrefix) {
		return bad()
	}
	rec, err := store.APITokenByHash(ctx, hashToken(token))
	if errors.Is(err, appstore.ErrNotFound) {
		return bad()
	}
	if err != nil {
		return appstore.User{}, TokenGrant{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		return bad()
	}
	user, err := store.UserByID(ctx, rec.UserID)
	if errors.Is(err, appstore.ErrNotFound) {
		return bad()
	}
	if err != nil {
		return appstore.User{}, TokenGrant{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if user.Disabled {
		return appstore.User{}, TokenGrant{}, ErrBadToken
	}
	m.touchToken(ctx, store, rec.ID, now, m.opts.Proxies.ClientIP(r).String())
	return user, TokenGrant{ID: rec.ID, Name: rec.Name, Permissions: TokenPermissions(rec.Permissions)}, nil
}

// touchToken records a use, at most once a minute per token, so busy scripts don't
// write on every request.
func (m *Manager) touchToken(ctx context.Context, store *appstore.Store, id string, now time.Time, ip string) {
	m.mu.Lock()
	if last, ok := m.touched[id]; ok && now.Sub(last) < tokenTouchEvery {
		m.mu.Unlock()
		return
	}
	if len(m.touched) > 1000 {
		m.touched = map[string]time.Time{}
	}
	m.touched[id] = now
	m.mu.Unlock()
	_ = store.TouchAPIToken(ctx, id, now, ip)
}
