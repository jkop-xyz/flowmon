package flowstore

import (
	"context"
	"time"
)

// NotificationChannel is a stored Notification Channel. Settings is a JSON object of its
// plain settings; Secrets is a JSON object whose values are sealed. The notify package
// reads and writes both.
type NotificationChannel struct {
	ID       string
	Kind     string
	Name     string
	Enabled  bool
	Settings string
	Secrets  string
	// Owner is the id of the user a personal Channel belongs to; empty for a shared one.
	Owner   string
	Created time.Time
	Updated time.Time
}

// NotificationChannels returns every stored Channel, oldest first.
func (s *Store) NotificationChannels(ctx context.Context) ([]NotificationChannel, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, name, enabled, settings, secrets, coalesce(owner, ''), created, updated FROM notification_channels ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotificationChannel
	for rows.Next() {
		var c NotificationChannel
		if err := rows.Scan(&c.ID, &c.Kind, &c.Name, &c.Enabled, &c.Settings, &c.Secrets, &c.Owner, &c.Created, &c.Updated); err != nil {
			return nil, err
		}
		c.Created, c.Updated = c.Created.UTC(), c.Updated.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// PutNotificationChannel creates or replaces a Channel.
func (s *Store) PutNotificationChannel(ctx context.Context, c NotificationChannel) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO notification_channels (id, kind, name, enabled, settings, secrets, created, updated, owner)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Kind, c.Name, c.Enabled, c.Settings, c.Secrets, c.Created.UTC(), c.Updated.UTC(), c.Owner)
	return err
}

// DeleteNotificationChannel removes a Channel. Removing one that doesn't exist is not an error.
func (s *Store) DeleteNotificationChannel(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM notification_channels WHERE id = ?`, id)
	return err
}
