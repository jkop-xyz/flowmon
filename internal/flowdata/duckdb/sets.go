package duckdb

import (
	"context"
	"fmt"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The set operations (flowdata.Sets): the Flow Data that has no day.

var setTables = map[flowdata.Set]string{
	flowdata.SetASNOwners: "asn_names",
	flowdata.SetFirstSeen: "first_seen",
	flowdata.SetMarkers:   "flowdata_markers",
}

func (s *Store) setTable(set flowdata.Set) (string, error) {
	name, ok := setTables[set]
	if !ok {
		return "", fmt.Errorf("unknown set %q", set)
	}
	return name, nil
}

// CountSet counts the rows of set.
func (s *Store) CountSet(ctx context.Context, set flowdata.Set) (int64, error) {
	name, err := s.setTable(set)
	if err != nil {
		return 0, err
	}
	var n int64
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+name).Scan(&n)
	return n, err
}

// ExportSet streams the rows of set.
func (s *Store) ExportSet(ctx context.Context, set flowdata.Set, yield func([]flowdata.Row) error) error {
	name, err := s.setTable(set)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM `+name)
	if err != nil {
		return fmt.Errorf("exporting %s: %w", name, err)
	}
	defer rows.Close()
	n := len(flowdata.SetColumns(set))
	batch := make([]flowdata.Row, 0, exportBatch)
	for rows.Next() {
		row := make(flowdata.Row, n)
		ptrs := make([]any, n)
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range row {
			row[i] = exportValue(v)
		}
		batch = append(batch, row)
		if len(batch) == exportBatch {
			if err := yield(batch); err != nil {
				return err
			}
			batch = make([]flowdata.Row, 0, exportBatch)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		return yield(batch)
	}
	return nil
}

// ImportSet merges rows into set.
func (s *Store) ImportSet(ctx context.Context, set flowdata.Set, rows flowdata.Rows) error {
	name, err := s.setTable(set)
	if err != nil {
		return err
	}
	s.file.Lock()
	defer s.file.Unlock()
	var stmt string
	switch set {
	case flowdata.SetASNOwners:
		stmt = `INSERT INTO asn_names VALUES (?, ?, ?) ON CONFLICT (asn) DO UPDATE SET name = excluded.name, updated = excluded.updated
			WHERE excluded.updated > asn_names.updated`
	case flowdata.SetFirstSeen:
		stmt = `INSERT INTO first_seen VALUES (?, ?, ?, ?, ?) ON CONFLICT (mac, dimension, value) DO UPDATE SET
			first_seen = least(first_seen.first_seen, excluded.first_seen), last_seen = greatest(first_seen.last_seen, excluded.last_seen)`
	case flowdata.SetMarkers:
		stmt = `INSERT INTO flowdata_markers VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value WHERE excluded.value > flowdata_markers.value`
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	err = rows(func(batch []flowdata.Row) error {
		for _, r := range batch {
			if _, err := tx.ExecContext(ctx, stmt, r...); err != nil {
				return fmt.Errorf("importing %s: %w", name, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if set == flowdata.SetASNOwners {
		return s.loadASNNames(ctx)
	}
	return nil
}

// DropSets removes every row of every Set.
func (s *Store) DropSets(ctx context.Context) error {
	s.file.Lock()
	defer s.file.Unlock()
	for _, name := range setTables {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+name); err != nil {
			return fmt.Errorf("clearing %s: %w", name, err)
		}
	}
	s.mu.Lock()
	s.asns = map[uint32]string{}
	s.mu.Unlock()
	return nil
}
