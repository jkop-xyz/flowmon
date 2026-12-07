package appstore

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// APIToken is a personal API token. The token itself is never stored, only its hash.
type APIToken struct {
	ID     string
	UserID string
	Name   string
	// TokenHash is the SHA-256 of the token, in hex.
	TokenHash string
	// Prefix is the token's first characters, shown to tell tokens apart.
	Prefix string
	// Permissions is a comma-separated list of permission names.
	Permissions string
	CreatedAt   time.Time
	// ExpiresAt is zero for a token that never expires.
	ExpiresAt time.Time
	// LastUsedAt is zero until the token is first used.
	LastUsedAt time.Time
	LastUsedIP string
}

const apiTokenColumns = `id, user_id, name, token_hash, prefix, permissions, created_at, expires_at, last_used_at, last_used_ip`

func scanAPIToken(row rowScanner) (APIToken, error) {
	var t APIToken
	var created int64
	var expires, used sql.NullInt64
	if err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenHash, &t.Prefix, &t.Permissions, &created, &expires, &used, &t.LastUsedIP); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return APIToken{}, ErrNotFound
		}
		return APIToken{}, err
	}
	t.CreatedAt = time.UnixMilli(created).UTC()
	if expires.Valid {
		t.ExpiresAt = time.UnixMilli(expires.Int64).UTC()
	}
	if used.Valid {
		t.LastUsedAt = time.UnixMilli(used.Int64).UTC()
	}
	return t, nil
}

// CreateAPIToken stores t, filling in its ID.
func (s *Store) CreateAPIToken(ctx context.Context, t APIToken) (APIToken, error) {
	t.ID = newID()
	t.CreatedAt = t.CreatedAt.UTC().Truncate(time.Millisecond)
	var expires any
	if !t.ExpiresAt.IsZero() {
		t.ExpiresAt = t.ExpiresAt.UTC().Truncate(time.Millisecond)
		expires = t.ExpiresAt.UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO api_tokens (id, user_id, name, token_hash, prefix, permissions, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`), t.ID, t.UserID, t.Name, t.TokenHash, t.Prefix, t.Permissions, t.CreatedAt.UnixMilli(), expires)
	return t, err
}

// APITokenByHash looks a token up by the SHA-256 of the token. It does not check expiry.
func (s *Store) APITokenByHash(ctx context.Context, tokenHash string) (APIToken, error) {
	return scanAPIToken(s.db.QueryRowContext(ctx, s.q(`SELECT `+apiTokenColumns+` FROM api_tokens WHERE token_hash = ?`), tokenHash))
}

// ListAPITokens returns a user's tokens, newest first.
func (s *Store) ListAPITokens(ctx context.Context, userID string) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT `+apiTokenColumns+` FROM api_tokens WHERE user_id = ? ORDER BY created_at DESC, id`), userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteAPIToken revokes one of a user's tokens.
func (s *Store) DeleteAPIToken(ctx context.Context, userID, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM api_tokens WHERE id = ? AND user_id = ?`), id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchAPIToken records that a token was used.
func (s *Store) TouchAPIToken(ctx context.Context, id string, at time.Time, ip string) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE api_tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`), at.UnixMilli(), ip, id)
	return err
}

// APITokenCounts returns how many unexpired tokens each user has; users with none are
// absent.
func (s *Store) APITokenCounts(ctx context.Context, now time.Time) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT user_id, COUNT(*) FROM api_tokens WHERE expires_at IS NULL OR expires_at > ? GROUP BY user_id`), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
