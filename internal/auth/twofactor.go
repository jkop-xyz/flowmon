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
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/totp"
)

// Issuer is the name authenticator apps show for Flowmon's codes.
const Issuer = "Flowmon"

// Policy says whose password logins must use two-factor sign-in.
type Policy string

// Policies. A user who must but hasn't set it up is sent to do so after their password.
const (
	PolicyOff    Policy = "off"
	PolicyAdmins Policy = "admins"
	PolicyAll    Policy = "all"
)

const policySetting = "auth.require_2fa"

// ParsePolicy reads a policy name.
func ParsePolicy(s string) (Policy, error) {
	switch p := Policy(s); p {
	case PolicyOff, PolicyAdmins, PolicyAll:
		return p, nil
	}
	return "", fmt.Errorf("auth: unknown two-factor policy %q", s)
}

// Errors from the two-factor functions.
var (
	// ErrBadCode means the code or recovery code is wrong.
	ErrBadCode = errors.New("auth: wrong code")
	// ErrCodeReused means the code was right but already used in its time step.
	ErrCodeReused = errors.New("auth: that code was already used")
	// ErrBadChallenge means the pending login is unknown, expired or used up.
	ErrBadChallenge = errors.New("auth: the sign-in expired; start again")
	// ErrNoTwoFactor means the account has no 2FA to check against.
	ErrNoTwoFactor = errors.New("auth: two-factor sign-in isn't on")
	// ErrNoSetup means no setup was started, so there is no secret to confirm.
	ErrNoSetup = errors.New("auth: start the setup first")
	// ErrNoBox means 2FA secrets can't be sealed.
	ErrNoBox = errors.New("auth: no key to seal two-factor secrets")
)

// PendingTTL is how long a correct password waits for its second factor.
const PendingTTL = 5 * time.Minute

// maxPendingAttempts is how many wrong codes end a pending login.
const maxPendingAttempts = 5

// RecoveryCodeCount is how many recovery codes a user gets.
const RecoveryCodeCount = 10

// SecondFactorRequired is returned by Login when the password was right and a code is
// still needed. User is the account. No session exists yet.
type SecondFactorRequired struct {
	Challenge string
	ExpiresIn time.Duration
}

func (SecondFactorRequired) Error() string { return "auth: a second factor is required" }

type pendingLogin struct {
	userID string
	// stamp is the passwordStamp of the password the login passed with. CompleteLogin
	// checks it is still the account's, and puts it in the device cookie it sets.
	stamp    string
	expires  time.Time
	attempts int
}

func (m *Manager) beginPending(userID, stamp string) string {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := m.opts.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pending) >= 1000 {
		for k, p := range m.pending {
			if !now.Before(p.expires) {
				delete(m.pending, k)
			}
		}
	}
	if len(m.pending) >= 1000 {
		m.pending = map[string]*pendingLogin{}
	}
	m.pending[hashToken(token)] = &pendingLogin{userID: userID, stamp: stamp, expires: now.Add(PendingTTL)}
	return token
}

// reservePending returns the user a challenge belongs to, with the stamp of the
// password it passed with, and counts an attempt against it before the code is
// checked, so attempts made at the same time can't all get through. A challenge that
// has had its attempts is gone.
func (m *Manager) reservePending(challenge string) (userID, stamp string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending[hashToken(challenge)]
	if p == nil || !m.opts.Now().Before(p.expires) || p.attempts >= maxPendingAttempts {
		delete(m.pending, hashToken(challenge))
		return "", "", false
	}
	p.attempts++
	return p.userID, p.stamp, true
}

// refundPending takes back an attempt whose code was never checked.
func (m *Manager) refundPending(challenge string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pending[hashToken(challenge)]; p != nil && p.attempts > 0 {
		p.attempts--
	}
}

// endPending ends a pending login, and reports whether it was still there to end.
func (m *Manager) endPending(challenge string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := hashToken(challenge)
	_, ok := m.pending[key]
	delete(m.pending, key)
	return ok
}

// FactorMethod is which second factor a sign-in used.
type FactorMethod string

// Second factor methods.
const (
	MethodTOTP     FactorMethod = "totp"
	MethodRecovery FactorMethod = "recovery"
)

// looksLikeTOTP says whether a submitted code is six digits (spaces allowed), as
// opposed to a recovery code.
func looksLikeTOTP(code string) bool {
	code = strings.ReplaceAll(code, " ", "")
	if len(code) != totp.Digits {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (m *Manager) openSecret(sealed string) ([]byte, error) {
	if m.opts.Box == nil {
		return nil, ErrNoBox
	}
	text, err := m.opts.Box.Open(sealed)
	if err != nil {
		return nil, err
	}
	return totp.DecodeSecret(text)
}

// wrongFactor reports whether err says a second factor was wrong or reused.
func wrongFactor(err error) bool { return errors.Is(err, ErrBadCode) || errors.Is(err, ErrCodeReused) }

// settleFactor settles the second-factor attempt Reserve counted at now: a right code
// clears the user's failures, a wrong one keeps the attempt, and one never checked
// gets it back.
func (m *Manager) settleFactor(userID string, now time.Time, err error) {
	switch {
	case err == nil:
		m.TwoFactorLimiter.Reset(userID)
	case !wrongFactor(err):
		m.TwoFactorLimiter.Refund(userID, now)
	}
}

// CheckSecondFactor checks a TOTP code or a recovery code for a user who has 2FA on.
// A TOTP code works once per time step and a recovery code once ever. Wrong codes
// count against the user's failure limit, right ones clear it.
func (m *Manager) CheckSecondFactor(ctx context.Context, user appstore.User, code string) (method FactorMethod, err error) {
	store := m.store()
	if store == nil {
		return "", ErrNoStore
	}
	now := m.opts.Now()
	if ok, wait := m.TwoFactorLimiter.Reserve(user.ID, now); !ok {
		return "", RateLimitError{wait}
	}
	defer func() { m.settleFactor(user.ID, now, err) }()
	state, err := store.TOTP(ctx, user.ID)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !state.Enabled {
		return "", ErrNoTwoFactor
	}
	if looksLikeTOTP(code) {
		method = MethodTOTP
		secret, err := m.openSecret(state.Sealed)
		if err != nil {
			return "", err
		}
		step, ok := totp.Verify(secret, code, now)
		if !ok {
			return method, ErrBadCode
		}
		fresh, err := store.AcceptTOTPStep(ctx, user.ID, step)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if !fresh {
			// Someone who has seen this code can replay it, so it counts as a failure.
			return method, ErrCodeReused
		}
	} else {
		method = MethodRecovery
		used, err := store.UseRecoveryCode(ctx, user.ID, hashRecoveryCode(user.ID, code))
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if !used {
			return method, ErrBadCode
		}
	}
	return method, nil
}

// CompleteLogin finishes a sign-in that Login answered with SecondFactorRequired: a
// right code starts the session and sets the device cookie. The sign-in is over when the
// account's password isn't the one it passed with any more, when the account was disabled
// or deleted, and when its two-factor sign-in was turned off or reset. The user is returned
// whenever the challenge named one, so a failure can be recorded against them.
func (m *Manager) CompleteLogin(ctx context.Context, w http.ResponseWriter, r *http.Request, challenge, code string) (user appstore.User, method FactorMethod, err error) {
	now := m.opts.Now()
	src := m.Source(r)
	if ok, wait := m.IPLimiter.Reserve(src, now); !ok {
		return appstore.User{}, "", RateLimitError{wait}
	}
	defer func() {
		switch {
		case err == nil:
			m.IPLimiter.Reset(src)
		case !wrongFactor(err):
			m.IPLimiter.Refund(src, now)
		}
	}()
	store := m.store()
	if store == nil {
		return appstore.User{}, "", ErrNoStore
	}
	if !m.opts.Available() {
		return appstore.User{}, "", ErrUnavailable
	}
	userID, stamp, ok := m.reservePending(challenge)
	if !ok {
		return appstore.User{}, "", ErrBadChallenge
	}
	user, err = store.UserByID(ctx, userID)
	if errors.Is(err, appstore.ErrNotFound) || (err == nil && (user.Disabled || !user.TwoFactor || stamp != passwordStamp(user.PasswordHash))) {
		m.endPending(challenge)
		return appstore.User{}, "", ErrBadChallenge
	}
	if err != nil {
		m.refundPending(challenge)
		return appstore.User{}, "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	method, err = m.CheckSecondFactor(ctx, user, code)
	switch {
	case wrongFactor(err):
		if spent(m.IPLimiter, src, now) || spent(m.TwoFactorLimiter, user.ID, now) {
			err = fmt.Errorf("%w; %w", err, ErrLockedOut)
		}
		return user, method, err
	case err != nil:
		m.refundPending(challenge)
		return user, method, err
	}
	if !m.endPending(challenge) {
		return user, method, ErrBadChallenge // it was revoked, or finished, while the code was checked
	}
	if err := store.RecordLogin(ctx, user.ID, now); err != nil {
		return user, method, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	user.LastLoginAt = now
	if err := m.StartSession(ctx, w, r, user); errors.Is(err, ErrAccountChanged) {
		return appstore.User{}, "", ErrBadChallenge
	} else if err != nil {
		return user, method, err
	}
	m.rememberDevice(w, r, user.ID, stamp, now)
	return user, method, nil
}

// BeginSetup starts two-factor setup: it stores a new unconfirmed secret and returns
// it with the address to show as a QR code. Starting again replaces the secret.
func (m *Manager) BeginSetup(ctx context.Context, user appstore.User) (secret, uri string, err error) {
	store := m.store()
	if store == nil {
		return "", "", ErrNoStore
	}
	if m.opts.Box == nil {
		return "", "", ErrNoBox
	}
	raw, err := totp.NewSecret()
	if err != nil {
		return "", "", err
	}
	secret = totp.EncodeSecret(raw)
	sealed, err := m.opts.Box.Seal(secret)
	if err != nil {
		return "", "", err
	}
	if err := store.SetPendingTOTP(ctx, user.ID, sealed); err != nil {
		return "", "", err
	}
	return secret, totp.URI(Issuer, user.Username, raw), nil
}

// Enable confirms the pending secret with a code from the app, turns 2FA on, and
// returns the recovery codes. This is the only time they are shown.
func (m *Manager) Enable(ctx context.Context, user appstore.User, code string) (_ []string, err error) {
	store := m.store()
	if store == nil {
		return nil, ErrNoStore
	}
	now := m.opts.Now()
	if ok, wait := m.TwoFactorLimiter.Reserve(user.ID, now); !ok {
		return nil, RateLimitError{wait}
	}
	defer func() { m.settleFactor(user.ID, now, err) }()
	state, err := store.TOTP(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	if state.Enabled {
		return nil, appstore.ErrTwoFactorOn
	}
	if state.Sealed == "" {
		return nil, ErrNoSetup
	}
	secret, err := m.openSecret(state.Sealed)
	if err != nil {
		return nil, err
	}
	step, ok := totp.Verify(secret, code, now)
	if !ok {
		return nil, ErrBadCode
	}
	codes, hashes, err := newRecoveryCodes(user.ID)
	if err != nil {
		return nil, err
	}
	if err := store.EnableTOTP(ctx, user.ID, step, hashes, now); err != nil {
		return nil, err
	}
	m.Revoke(user.ID)
	return codes, nil
}

// RegenerateRecoveryCodes replaces the user's recovery codes; the old ones stop working.
func (m *Manager) RegenerateRecoveryCodes(ctx context.Context, user appstore.User) ([]string, error) {
	store := m.store()
	if store == nil {
		return nil, ErrNoStore
	}
	codes, hashes, err := newRecoveryCodes(user.ID)
	if err != nil {
		return nil, err
	}
	if err := store.ReplaceRecoveryCodes(ctx, user.ID, hashes, m.opts.Now()); err != nil {
		return nil, err
	}
	return codes, nil
}

// Disable turns the user's own 2FA off.
func (m *Manager) Disable(ctx context.Context, userID string) error {
	store := m.store()
	if store == nil {
		return ErrNoStore
	}
	if err := store.DisableTOTP(ctx, userID); err != nil {
		return err
	}
	m.Revoke(userID)
	return nil
}

// Reset removes a user's 2FA and ends their sessions: an admin's way back in for
// someone who lost their phone and recovery codes.
func (m *Manager) Reset(ctx context.Context, userID string) error {
	store := m.store()
	if store == nil {
		return ErrNoStore
	}
	if err := store.ClearTwoFactor(ctx, userID); err != nil {
		return err
	}
	m.Revoke(userID)
	return nil
}

// CanSealSecrets says whether two-factor sign-in can be set up.
func (m *Manager) CanSealSecrets() bool { return m.opts.Box != nil }

// Policy returns the setting for who must use 2FA. It is remembered for a short while,
// and the last known value is used when the App Store doesn't answer.
func (m *Manager) Policy(ctx context.Context) Policy {
	now := m.opts.Now()
	m.mu.Lock()
	p, at := m.policy, m.policyAt
	m.mu.Unlock()
	if p != "" && now.Sub(at) < m.opts.CacheTTL {
		return p
	}
	store := m.store()
	if store == nil || !m.opts.Available() {
		return orOff(p)
	}
	v, err := store.Setting(ctx, policySetting)
	switch {
	case errors.Is(err, appstore.ErrNotFound):
		v = string(PolicyOff)
	case err != nil:
		return orOff(p)
	}
	pol, err := ParsePolicy(v)
	if err != nil {
		pol = PolicyOff
	}
	m.mu.Lock()
	m.policy, m.policyAt = pol, now
	m.mu.Unlock()
	return pol
}

func orOff(p Policy) Policy {
	if p == "" {
		return PolicyOff
	}
	return p
}

// SetPolicy saves the setting.
func (m *Manager) SetPolicy(ctx context.Context, p Policy) error {
	store := m.store()
	if store == nil {
		return ErrNoStore
	}
	now := m.opts.Now()
	if err := store.SetSetting(ctx, policySetting, string(p), now); err != nil {
		return err
	}
	m.mu.Lock()
	m.policy, m.policyAt = p, now
	m.mu.Unlock()
	return nil
}

// RequiredFor says whether the policy covers the user. Accounts without a password
// sign in through their provider, which handles its own second factor, so the policy
// never applies to them.
func (m *Manager) RequiredFor(ctx context.Context, u appstore.User) bool {
	if u.PasswordHash == "" {
		return false
	}
	switch m.Policy(ctx) {
	case PolicyAll:
		return true
	case PolicyAdmins:
		return u.Role == string(RoleAdmin)
	}
	return false
}

// MustSetUpTwoFactor says whether the policy requires 2FA of this user and they
// haven't turned it on.
func (m *Manager) MustSetUpTwoFactor(ctx context.Context, u appstore.User) bool {
	return !u.TwoFactor && m.RequiredFor(ctx, u)
}

// recoveryAlphabet leaves out characters that are easy to misread.
const recoveryAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// newRecoveryCodes returns RecoveryCodeCount fresh codes, as shown to the user
// (xxxxx-xxxxx), and the hashes to store.
func newRecoveryCodes(userID string) (codes, hashes []string, err error) {
	for range RecoveryCodeCount {
		raw := make([]byte, 10)
		if _, err := rand.Read(raw); err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		for i, v := range raw {
			if i == 5 {
				b.WriteByte('-')
			}
			// 31 symbols: rejection isn't needed for a code this long, and the tiny
			// modulo bias costs under a bit of the 49 bits.
			b.WriteByte(recoveryAlphabet[int(v)%len(recoveryAlphabet)])
		}
		codes = append(codes, b.String())
		hashes = append(hashes, hashRecoveryCode(userID, b.String()))
	}
	return codes, hashes, nil
}

// hashRecoveryCode is what is stored for a recovery code. The code is random and long,
// so a plain SHA-256 holds; the user ID keeps equal codes of two users apart.
func hashRecoveryCode(userID, code string) string {
	norm := strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(code))
	sum := sha256.Sum256([]byte("flowmon recovery code:" + userID + ":" + norm))
	return hex.EncodeToString(sum[:])
}
