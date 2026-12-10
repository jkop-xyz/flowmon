package duckdb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// SumDay adds up the sum columns of a day (flowdata.SumColumns).
func (s *Store) SumDay(ctx context.Context, t flowdata.Table, day time.Time) ([]float64, error) {
	cols := flowdata.SumColumns(t)
	out := make([]float64, len(cols))
	if len(cols) == 0 {
		return out, nil
	}
	p, err := s.partition(t, day)
	if err != nil || !p.exists {
		return out, err
	}
	exprs := make([]string, len(cols))
	for i, c := range cols {
		exprs[i] = "coalesce(sum(" + c + ")::DOUBLE, 0)"
	}
	q, args := p.selectFrom(strings.Join(exprs, ", "))
	ptrs := make([]any, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	if err := s.db.QueryRowContext(ctx, q, args...).Scan(ptrs...); err != nil {
		return nil, fmt.Errorf("summing %s: %w", p.name, err)
	}
	return out, nil
}

// SumSet adds up what a count can't tell of a Set.
func (s *Store) SumSet(ctx context.Context, set flowdata.Set) ([]float64, error) {
	var q string
	switch set {
	case flowdata.SetFirstSeen:
		q = `SELECT coalesce(sum(epoch(first_seen)), 0)::DOUBLE, coalesce(sum(epoch(last_seen)), 0)::DOUBLE FROM first_seen`
	case flowdata.SetASNOwners:
		q = `SELECT coalesce(sum(asn), 0)::DOUBLE FROM asn_names`
	default:
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	out := make([]float64, len(cols))
	ptrs := make([]any, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	if rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

// TopRemoteState lists the built Top Remote IPs periods from from on.
func (s *Store) TopRemoteState(_ context.Context, from time.Time) ([]flowdata.TopState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []flowdata.TopState
	for p := range s.topBuilt {
		if !p.start().Before(from) {
			out = append(out, flowdata.TopState{Granularity: p.gran, Period: p.start(), Dirty: s.topDirty[p]})
		}
	}
	return out, nil
}

// SetTopRemoteState makes the built periods from from on exactly states. A stale period is
// noted as built before its start, so a restart finds the Flows that arrived after and marks
// it stale again.
func (s *Store) SetTopRemoteState(ctx context.Context, from time.Time, states []flowdata.TopState) error {
	s.file.Lock()
	defer s.file.Unlock()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM top_remote_built WHERE period >= ?`, from.UTC()); err != nil {
		return fmt.Errorf("noting built Top Remote IPs: %w", err)
	}
	s.mu.Lock()
	for p := range s.topBuilt {
		if !p.start().Before(from) {
			delete(s.topBuilt, p)
			delete(s.topDirty, p)
		}
	}
	s.mu.Unlock()
	for _, st := range states {
		at := time.Now().UTC()
		if st.Dirty {
			at = st.Period.Add(-time.Hour)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO top_remote_built VALUES (?, ?, ?)
			ON CONFLICT (granularity, period) DO UPDATE SET built_at = excluded.built_at`, st.Granularity, st.Period.UTC(), at); err != nil {
			return fmt.Errorf("noting built Top Remote IPs: %w", err)
		}
		k := period{st.Granularity, st.Period.Unix()}
		s.mu.Lock()
		s.topBuilt[k] = true
		if st.Dirty {
			s.topDirty[k] = true
		}
		s.mu.Unlock()
	}
	return nil
}
