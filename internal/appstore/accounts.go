package appstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// ErrNotFound is returned when a row doesn't exist.
var ErrNotFound = errors.New("appstore: not found")

// ErrExists is returned when a unique value is already taken.
var ErrExists = errors.New("appstore: already exists")

// User is an account.
type User struct {
	ID           string
	Username     string
	PasswordHash string
	// Role is the role name (admin, operator or viewer); the auth package parses it.
	Role     string
	Disabled bool
	// Email is optional and unverified; notifications use it.
	Email string
	// LastLoginAt is zero until the user first signs in.
	LastLoginAt time.Time
	// MustChangePassword is set on one-time passwords: the user can do nothing but
	// choose a new one.
	MustChangePassword bool
	// TwoFactor is set once the user has confirmed an authenticator app.
	TwoFactor bool
	CreatedAt time.Time
}

// ErrLastAdmin is returned when a change would leave no active Admin.
var ErrLastAdmin = errors.New("appstore: that would leave no active admin")

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func isUniqueViolation(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate key")
}

// CreateUser adds a user. Usernames are unique, compared case-insensitively.
func (s *Store) CreateUser(ctx context.Context, username, passwordHash, role string, now time.Time) (User, error) {
	return s.CreateUserOneTime(ctx, username, passwordHash, role, false, now)
}

// CreateUserOneTime adds a user whose password they must change at first sign-in when
// mustChange is set.
func (s *Store) CreateUserOneTime(ctx context.Context, username, passwordHash, role string, mustChange bool, now time.Time) (User, error) {
	u := User{ID: newID(), Username: strings.ToLower(strings.TrimSpace(username)), PasswordHash: passwordHash, Role: role,
		MustChangePassword: mustChange, CreatedAt: now.UTC().Truncate(time.Millisecond)}
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO users (id, username, password_hash, role, disabled, must_change_password, created_at) VALUES (?, ?, ?, ?, 0, ?, ?)`),
		u.ID, u.Username, u.PasswordHash, role, boolInt(mustChange), u.CreatedAt.UnixMilli())
	if err != nil {
		if isUniqueViolation(err) {
			return User{}, ErrExists
		}
		return User{}, err
	}
	return u, nil
}

// CountUsers returns how many users exist.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

type rowScanner interface{ Scan(dest ...any) error }

func scanUser(row rowScanner) (User, error) {
	var u User
	var disabled, must, twoFactor int
	var created int64
	var email sql.NullString
	var lastLogin sql.NullInt64
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &created, &email, &lastLogin, &must, &twoFactor); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	u.Disabled, u.CreatedAt, u.MustChangePassword, u.Email, u.TwoFactor = disabled != 0, time.UnixMilli(created).UTC(), must != 0, email.String, twoFactor != 0
	if lastLogin.Valid {
		u.LastLoginAt = time.UnixMilli(lastLogin.Int64).UTC()
	}
	return u, nil
}

const userColumns = `id, username, password_hash, role, disabled, created_at, email, last_login_at, must_change_password, totp_enabled`

// ListUsers returns every user, ordered by username.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserByUsername looks a user up by username (case-insensitive).
func (s *Store) UserByUsername(ctx context.Context, username string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, s.q(`SELECT `+userColumns+` FROM users WHERE username = ?`), strings.ToLower(strings.TrimSpace(username))))
}

// UserByID looks a user up by ID.
func (s *Store) UserByID(ctx context.Context, id string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, s.q(`SELECT `+userColumns+` FROM users WHERE id = ?`), id))
}

// SetPassword replaces a user's password hash and ends all their sessions.
func (s *Store) SetPassword(ctx context.Context, userID, passwordHash string) error {
	return s.setPassword(ctx, userID, passwordHash, false)
}

// SetOneTimePassword is SetPassword for a password an admin chose: the user must
// change it at next sign-in.
func (s *Store) SetOneTimePassword(ctx context.Context, userID, passwordHash string) error {
	return s.setPassword(ctx, userID, passwordHash, true)
}

func (s *Store) setPassword(ctx context.Context, userID, passwordHash string, mustChange bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q(`UPDATE users SET password_hash = ?, must_change_password = ? WHERE id = ?`), passwordHash, boolInt(mustChange), userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM sessions WHERE user_id = ?`), userID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetEmail saves a user's email address; "" clears it.
func (s *Store) SetEmail(ctx context.Context, userID, email string) error {
	var v any
	if email != "" {
		v = email
	}
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE users SET email = ? WHERE id = ?`), v, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordLogin remembers when a user last signed in.
func (s *Store) RecordLogin(ctx context.Context, userID string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE users SET last_login_at = ? WHERE id = ?`), now.UnixMilli(), userID)
	return err
}

// UserChange is a change to a user's role or disabled flag; nil fields stay as they are.
type UserChange struct {
	Role     *string
	Disabled *bool
}

// UpdateUser applies change and, when the role or the disabled flag really changes,
// ends the user's sessions in the same transaction. A change that would leave no
// active Admin fails with ErrLastAdmin.
func (s *Store) UpdateUser(ctx context.Context, userID string, change UserChange) error {
	return s.changeUser(ctx, userID, func(tx *sql.Tx, u User) (changed, leavesAdmins bool, err error) {
		role, disabled := u.Role, u.Disabled
		if change.Role != nil {
			role = *change.Role
		}
		if change.Disabled != nil {
			disabled = *change.Disabled
		}
		if role == u.Role && disabled == u.Disabled {
			return false, false, nil
		}
		_, err = tx.ExecContext(ctx, s.q(`UPDATE users SET role = ?, disabled = ? WHERE id = ?`), role, boolInt(disabled), userID)
		return true, role != "admin" || disabled, err
	})
}

// DeleteUser removes a user with their sessions, preferences and identities. Deleting
// the last active Admin fails with ErrLastAdmin.
func (s *Store) DeleteUser(ctx context.Context, userID string) error {
	return s.changeUser(ctx, userID, func(tx *sql.Tx, _ User) (bool, bool, error) {
		_, err := tx.ExecContext(ctx, s.q(`DELETE FROM users WHERE id = ?`), userID)
		return true, true, err
	})
}

// changeUser runs apply on a user in a transaction. apply reports whether it changed
// the user, and whether that stops them being an active Admin; if they were the last
// one the transaction rolls back. A change also ends the user's sessions.
func (s *Store) changeUser(ctx context.Context, userID string, apply func(*sql.Tx, User) (changed, leavesAdmins bool, err error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Lock the active Admins so two concurrent demotions can't both pass the check.
	lock := ""
	if s.driver == Postgres {
		lock = " FOR UPDATE"
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM users WHERE role = 'admin' AND disabled = 0`+lock)
	if err != nil {
		return err
	}
	admins := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		admins[id] = true
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	u, err := scanUser(tx.QueryRowContext(ctx, s.q(`SELECT `+userColumns+` FROM users WHERE id = ?`), userID))
	if err != nil {
		return err
	}
	changed, leaves, err := apply(tx, u)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if leaves && admins[userID] && len(admins) == 1 {
		return ErrLastAdmin
	}
	if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM sessions WHERE user_id = ?`), userID); err != nil {
		return err
	}
	return tx.Commit()
}

// AddIdentity links an external login (for example an OIDC provider and subject) to a user.
func (s *Store) AddIdentity(ctx context.Context, provider, subject, userID string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO identities (provider, subject, user_id, created_at) VALUES (?, ?, ?, ?)`),
		provider, subject, userID, now.UnixMilli())
	if err != nil && isUniqueViolation(err) {
		return ErrExists
	}
	return err
}

// UserByIdentity finds the user an external login belongs to.
func (s *Store) UserByIdentity(ctx context.Context, provider, subject string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, s.q(`SELECT u.id, u.username, u.password_hash, u.role, u.disabled, u.created_at, u.email, u.last_login_at, u.must_change_password, u.totp_enabled
		FROM identities i JOIN users u ON u.id = i.user_id WHERE i.provider = ? AND i.subject = ?`), provider, subject))
}

// CreateUserWithIdentity adds a user with no password and links an external login to
// them in one step, so a failure leaves neither behind. ErrExists means the username is
// taken or the login is already linked.
func (s *Store) CreateUserWithIdentity(ctx context.Context, username, role, provider, subject string, now time.Time) (User, error) {
	u := User{ID: newID(), Username: strings.ToLower(strings.TrimSpace(username)), Role: role, CreatedAt: now.UTC().Truncate(time.Millisecond)}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO users (id, username, password_hash, role, disabled, must_change_password, created_at) VALUES (?, ?, '', ?, 0, 0, ?)`),
		u.ID, u.Username, role, u.CreatedAt.UnixMilli()); err != nil {
		if isUniqueViolation(err) {
			return User{}, ErrExists
		}
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO identities (provider, subject, user_id, created_at) VALUES (?, ?, ?, ?)`),
		provider, subject, u.ID, now.UnixMilli()); err != nil {
		if isUniqueViolation(err) {
			return User{}, ErrExists
		}
		return User{}, err
	}
	return u, tx.Commit()
}

// IdentityUserIDs returns the IDs of users with at least one linked external login.
func (s *Store) IdentityUserIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user_id FROM identities`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// HasIdentity reports whether a user has a login linked from the provider.
func (s *Store) HasIdentity(ctx context.Context, userID, provider string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM identities WHERE user_id = ? AND provider = ?`), userID, provider).Scan(&n)
	return n > 0, err
}

// DeleteIdentities unlinks a user's logins from the provider.
func (s *Store) DeleteIdentities(ctx context.Context, userID, provider string) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM identities WHERE user_id = ? AND provider = ?`), userID, provider)
	return err
}

// Session is a server-side login session. Only a hash of its token is stored.
type Session struct {
	TokenHash  string
	UserID     string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
	ClientIP   string
	UserAgent  string
}

// CreateSession stores a session for a user who signed in while passwordHash was their
// password's. If it isn't any more, or the user is disabled or gone, it stores nothing and
// fails with ErrNotFound: what changed the account has ended its sessions, and this one
// would come after that.
func (s *Store) CreateSession(ctx context.Context, sess Session, passwordHash string) error {
	lock := ""
	if s.driver == Postgres {
		lock = " FOR SHARE" // wait for a change that isn't committed yet, as SQLite does for any write
	}
	res, err := s.db.ExecContext(ctx, s.q(`INSERT INTO sessions (token_hash, user_id, created_at, expires_at, last_seen_at, client_ip, user_agent)
		SELECT CAST(? AS TEXT), id, CAST(? AS BIGINT), CAST(? AS BIGINT), CAST(? AS BIGINT), CAST(? AS TEXT), CAST(? AS TEXT)
		FROM users WHERE id = ? AND password_hash = ? AND disabled = 0`+lock),
		sess.TokenHash, sess.CreatedAt.UnixMilli(), sess.ExpiresAt.UnixMilli(), sess.LastSeenAt.UnixMilli(), sess.ClientIP, sess.UserAgent, sess.UserID, passwordHash)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// SessionByTokenHash returns an unexpired session.
func (s *Store) SessionByTokenHash(ctx context.Context, tokenHash string, now time.Time) (Session, error) {
	var sess Session
	var created, expires, seen int64
	err := s.db.QueryRowContext(ctx, s.q(`SELECT token_hash, user_id, created_at, expires_at, last_seen_at, client_ip, user_agent
		FROM sessions WHERE token_hash = ? AND expires_at > ?`), tokenHash, now.UnixMilli()).
		Scan(&sess.TokenHash, &sess.UserID, &created, &expires, &seen, &sess.ClientIP, &sess.UserAgent)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	sess.CreatedAt, sess.ExpiresAt, sess.LastSeenAt = time.UnixMilli(created).UTC(), time.UnixMilli(expires).UTC(), time.UnixMilli(seen).UTC()
	return sess, nil
}

// SessionHashes returns the token hashes of all sessions.
func (s *Store) SessionHashes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT token_hash FROM sessions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out[h] = true
	}
	return out, rows.Err()
}

// TouchSession extends a session's expiry (sliding sessions).
func (s *Store) TouchSession(ctx context.Context, tokenHash string, seen, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE sessions SET last_seen_at = ?, expires_at = ? WHERE token_hash = ?`), seen.UnixMilli(), expires.UnixMilli(), tokenHash)
	return err
}

// DeleteSession ends a session.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM sessions WHERE token_hash = ?`), tokenHash)
	return err
}

// UserSessions lists a user's unexpired sessions, newest first.
func (s *Store) UserSessions(ctx context.Context, userID string, now time.Time) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT token_hash, user_id, created_at, expires_at, last_seen_at, client_ip, user_agent
		FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY created_at DESC`), userID, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var sess Session
		var created, expires, seen int64
		if err := rows.Scan(&sess.TokenHash, &sess.UserID, &created, &expires, &seen, &sess.ClientIP, &sess.UserAgent); err != nil {
			return nil, err
		}
		sess.CreatedAt, sess.ExpiresAt, sess.LastSeenAt = time.UnixMilli(created).UTC(), time.UnixMilli(expires).UTC(), time.UnixMilli(seen).UTC()
		out = append(out, sess)
	}
	return out, rows.Err()
}

// DeleteOtherSessions ends all of a user's sessions except keepTokenHash.
func (s *Store) DeleteOtherSessions(ctx context.Context, userID, keepTokenHash string) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM sessions WHERE user_id = ? AND token_hash <> ?`), userID, keepTokenHash)
	return err
}

// DeleteExpiredSessions removes sessions that have expired.
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM sessions WHERE expires_at <= ?`), now.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Setting returns a stored setting.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT value FROM settings WHERE key = ?`), key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

// SetSetting stores a setting.
func (s *Store) SetSetting(ctx context.Context, key, value string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`), key, value, now.UnixMilli())
	return err
}
