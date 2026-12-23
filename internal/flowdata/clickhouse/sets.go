package clickhouse

import (
	"context"
	"fmt"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// The set operations (flowdata.Sets): the Flow Data that has no day.

type setSpec struct {
	table string
	cols  []column
	// list and group read the merged rows.
	list, group string
}

var setSpecs = map[flowdata.Set]*setSpec{
	flowdata.SetASNOwners: {table: tblASN, cols: []column{u32("asn"), str("name"), tm("updated")},
		list: `asn, argMax(name, updated), max(updated)`, group: `asn`},
	flowdata.SetFirstSeen: {table: tblSeen, cols: []column{str("mac"), str("dimension"), str("value"), tm("first_seen"), tm("last_seen")},
		list: `mac, dimension, value, min(first_seen), max(last_seen)`, group: `mac, dimension, value`},
	flowdata.SetMarkers: {table: tblMarker, cols: []column{str("key"), str("value")},
		list: `key, argMax(value, version)`, group: `key`},
}

func setOf(set flowdata.Set) (*setSpec, error) {
	sp, ok := setSpecs[set]
	if !ok {
		return nil, fmt.Errorf("unknown set %q", set)
	}
	return sp, nil
}

// CountSet counts the rows of set.
func (s *Store) CountSet(ctx context.Context, set flowdata.Set) (int64, error) {
	sp, err := setOf(set)
	if err != nil {
		return 0, err
	}
	var n uint64
	err = s.long.QueryRow(ctx, chconn.Count, `SELECT count() FROM (SELECT 1 FROM `+s.qual(sp.table)+` GROUP BY `+sp.group+`)`).Scan(&n)
	return int64(n), err
}

// ExportSet streams the rows of set.
func (s *Store) ExportSet(ctx context.Context, set flowdata.Set, yield func([]flowdata.Row) error) error {
	sp, err := setOf(set)
	if err != nil {
		return err
	}
	rows, err := s.long.Query(exportCtx(ctx), chconn.Export, `SELECT `+sp.list+` FROM `+s.qual(sp.table)+` GROUP BY `+sp.group)
	if err != nil {
		return fmt.Errorf("exporting %s: %w", sp.table, err)
	}
	defer rows.Close()
	batch := make([]flowdata.Row, 0, exportBatch)
	for rows.Next() {
		hs := make([]any, len(sp.cols))
		for i, c := range sp.cols {
			hs[i] = holder(c.kind)
		}
		if err := rows.Scan(hs...); err != nil {
			return err
		}
		row := make(flowdata.Row, len(hs))
		for i, c := range sp.cols {
			row[i] = value(c.kind, hs[i])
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

// ImportSet merges rows into set. Importing the same rows again changes nothing: ASN
// Owner names keep the later update, first-seen rows the earliest first and latest last
// time, and a marker keeps the later value.
func (s *Store) ImportSet(ctx context.Context, set flowdata.Set, rows flowdata.Rows) error {
	sp, err := setOf(set)
	if err != nil {
		return err
	}
	if err := s.owned(); err != nil {
		return err
	}
	err = rows(func(batch []flowdata.Row) error {
		if set == flowdata.SetMarkers {
			return s.importMarkers(ctx, batch)
		}
		b, err := s.write.PrepareBatch(ctx, `INSERT INTO `+s.qual(sp.table)+` (`+setColumnList(set)+`)`)
		if err != nil {
			return err
		}
		for _, r := range batch {
			if err := appendRow(b, sp.cols, r); err != nil {
				_ = b.Abort()
				return fmt.Errorf("importing %s: %w", sp.table, err)
			}
		}
		return b.Send()
	})
	if err != nil {
		return err
	}
	if set == flowdata.SetASNOwners {
		return s.loadASNNames(ctx)
	}
	return nil
}

func setColumnList(set flowdata.Set) string {
	out := ""
	for i, c := range flowdata.SetColumns(set) {
		if i > 0 {
			out += ", "
		}
		out += c
	}
	return out
}

func (s *Store) importMarkers(ctx context.Context, batch []flowdata.Row) error {
	for _, r := range batch {
		key, _ := r[0].(string)
		val, _ := r[1].(string)
		// Markers are times, written in one width, so the later one is the greater text.
		if have, ok, err := s.marker(ctx, key); err != nil {
			return err
		} else if ok && have >= val {
			continue
		}
		if err := s.setMarker(ctx, key, val); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) marker(ctx context.Context, key string) (string, bool, error) {
	var n uint64
	var v string
	if err := s.write.QueryRow(ctx, `SELECT count(), argMax(value, version) FROM `+s.qual(tblMarker)+` WHERE key = ?`, key).Scan(&n, &v); err != nil {
		return "", false, err
	}
	return v, n > 0, nil
}

func (s *Store) setMarker(ctx context.Context, key, value string) error {
	return s.write.Exec(ctx, `INSERT INTO `+s.qual(tblMarker)+` (key, value, version) SELECT ?, ?, toUnixTimestamp64Micro(now64(6, 'UTC'))`, key, value)
}

// DropSets removes every row of every Set.
func (s *Store) DropSets(ctx context.Context) error {
	if err := s.owned(); err != nil {
		return err
	}
	for _, sp := range setSpecs {
		if err := s.long.Exec(ctx, chconn.Swap, `TRUNCATE TABLE `+s.qual(sp.table)); err != nil {
			return fmt.Errorf("clearing %s: %w", sp.table, err)
		}
	}
	s.mu.Lock()
	s.asns = map[uint32]string{}
	s.mu.Unlock()
	return nil
}
