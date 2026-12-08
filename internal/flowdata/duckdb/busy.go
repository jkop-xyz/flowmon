package duckdb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// BusyMACs returns the MACs that Flows had in [from, to), from the hour Rollups of the
// hours it covers. Merges are not applied: that is the caller's state.
func (s *Store) BusyMACs(ctx context.Context, from, to time.Time) ([]string, error) {
	tables := s.rollupTablesFor(flowdata.Hour, from.UTC().Truncate(time.Hour), to.UTC())
	if len(tables) == 0 {
		return nil, nil
	}
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT DISTINCT local_mac AS mac FROM %s WHERE bucket >= $1 AND bucket < $2 AND local_mac <> ''`, t)
	}
	rows, err := s.db.QueryContext(ctx, strings.Join(parts, "\nUNION\n"), from.UTC().Truncate(time.Hour), to.UTC())
	if err != nil {
		return nil, fmt.Errorf("busy MACs: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
