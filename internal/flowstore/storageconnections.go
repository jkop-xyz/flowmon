package flowstore

import (
	"context"

	"github.com/jkop-xyz/flowmon/internal/storeengine"
)

// StorageConnections returns the saved connections to external storage engines, oldest
// first.
func (s *Store) StorageConnections(ctx context.Context) ([]storeengine.Row, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, engine, settings, created FROM storage_connections ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storeengine.Row
	for rows.Next() {
		var r storeengine.Row
		if err := rows.Scan(&r.ID, &r.Name, &r.Engine, &r.Settings, &r.Created); err != nil {
			return nil, err
		}
		r.Created = r.Created.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutStorageConnection creates or replaces a connection.
func (s *Store) PutStorageConnection(ctx context.Context, r storeengine.Row) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO storage_connections VALUES (?, ?, ?, ?, ?)`,
		r.ID, r.Name, r.Engine, r.Settings, r.Created.UTC())
	return err
}

// DeleteStorageConnection removes a connection. Removing one that doesn't exist is not an error.
func (s *Store) DeleteStorageConnection(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM storage_connections WHERE id = ?`, id)
	return err
}
