package duckdb

import (
	"context"
	"database/sql"
	"errors"
)

// Markers are progress the engine keeps for itself, such as how far Domain Rollups are
// built. They are Flow Data, not settings: they say what is in this engine's tables, so
// they move or reset with them.

func (s *Store) marker(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM flowdata_markers WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (s *Store) setMarker(ctx context.Context, key, value string) error {
	return saveMarker(ctx, s.db, key, value)
}

func saveMarker(ctx context.Context, ex execer, key, value string) error {
	_, err := ex.ExecContext(ctx, `INSERT OR REPLACE INTO flowdata_markers VALUES (?, ?)`, key, value)
	return err
}
