package flowstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storemove"
)

var _ storemove.Ledger = (*Store)(nil)

// Move returns the state of a store's move between engines; for a store that never moved,
// the built-in DuckDB serves it.
func (s *Store) Move(ctx context.Context, store string) (storemove.State, error) {
	st := storemove.State{Store: store, Active: storemove.Builtin, Copied: map[time.Time]int64{}}
	var started, switched sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT active, target, paused, old, started, switched FROM store_moves WHERE store = ?`, store).
		Scan(&st.Active, &st.Target, &st.Paused, &st.Old, &started, &switched)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return st, err
	}
	st.Started, st.Switched = started.Time.UTC(), switched.Time.UTC()
	if !started.Valid {
		st.Started = time.Time{}
	}
	if !switched.Valid {
		st.Switched = time.Time{}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT day, records FROM store_move_days WHERE store = ?`, store)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var day time.Time
		var n int64
		if err := rows.Scan(&day, &n); err != nil {
			return st, err
		}
		st.Copied[storemove.Day(day)] = n
	}
	return st, rows.Err()
}

// SaveMove replaces the state of the store, and the days it lists as copied, in one
// transaction.
func (s *Store) SaveMove(ctx context.Context, st storemove.State) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	nullTime := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.UTC()
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO store_moves VALUES (?, ?, ?, ?, ?, ?, ?)`,
		st.Store, st.Active, st.Target, st.Paused, st.Old, nullTime(st.Started), nullTime(st.Switched)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM store_move_days WHERE store = ?`, st.Store); err != nil {
		return err
	}
	for day, n := range st.Copied {
		if _, err := tx.ExecContext(ctx, `INSERT INTO store_move_days VALUES (?, ?, ?)`, st.Store, storemove.Day(day), n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveCopied records one day as copied.
func (s *Store) SaveCopied(ctx context.Context, store string, day time.Time, records int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO store_move_days VALUES (?, ?, ?)`, store, storemove.Day(day), records)
	return err
}
