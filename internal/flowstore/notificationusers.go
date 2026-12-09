package flowstore

import (
	"context"
	"time"
)

// NotificationUser is the Flow Store's copy of a user: the delivery addresses a message
// to them needs. Users live in the App Store; the copy lets sending work while it is down
// (ADR 0001, ADR 0007). Username, Email, Disabled and ReadsLogs are refreshed from the App Store.
// UseEmail and MutedRules are the user's own notification settings and live only here.
type NotificationUser struct {
	ID       string
	Username string
	Email    string
	Disabled bool
	// ReadsLogs says the user's role may read logs, refreshed with the others.
	ReadsLogs bool
	// UseEmail says the user asked to get messages at Email.
	UseEmail bool
	// MutedRules is JSON: the ids of the Rules the user turned off for themselves.
	MutedRules string
	Updated    time.Time
}

// NotificationUsers returns every user's copy, by username.
func (s *Store) NotificationUsers(ctx context.Context) ([]NotificationUser, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, username, email, disabled, coalesce(reads_logs, false), use_email, muted_rules, updated FROM notification_users ORDER BY username, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotificationUser
	for rows.Next() {
		var u NotificationUser
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.Disabled, &u.ReadsLogs, &u.UseEmail, &u.MutedRules, &u.Updated); err != nil {
			return nil, err
		}
		u.Updated = u.Updated.UTC()
		out = append(out, u)
	}
	return out, rows.Err()
}

// SyncNotificationUsers makes the copy match the App Store's users: it adds users and
// refreshes username, email and disabled, which leaves the user's own settings alone, and
// removes the copy of a user that is gone. It returns the ids it removed.
func (s *Store) SyncNotificationUsers(ctx context.Context, users []NotificationUser) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	present := map[string]bool{}
	for _, u := range users {
		present[u.ID] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_users (id, username, email, disabled, reads_logs, use_email, muted_rules, updated)
			VALUES (?, ?, ?, ?, ?, false, '[]', ?)
			ON CONFLICT (id) DO UPDATE SET username = excluded.username, email = excluded.email, disabled = excluded.disabled,
				reads_logs = excluded.reads_logs, updated = excluded.updated`,
			u.ID, u.Username, u.Email, u.Disabled, u.ReadsLogs, now); err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM notification_users`)
	if err != nil {
		return nil, err
	}
	var gone []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !present[id] {
			gone = append(gone, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	for _, id := range gone {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_users WHERE id = ?`, id); err != nil {
			return nil, err
		}
	}
	return gone, tx.Commit()
}

// SetNotificationUserSettings saves a user's own settings. It does nothing for a user
// that isn't in the copy.
func (s *Store) SetNotificationUserSettings(ctx context.Context, id string, useEmail bool, mutedRules string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_users SET use_email = ?, muted_rules = ?, updated = ? WHERE id = ?`,
		useEmail, mutedRules, time.Now().UTC(), id)
	return err
}
