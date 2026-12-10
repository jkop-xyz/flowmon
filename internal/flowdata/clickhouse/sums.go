package clickhouse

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
	sp, err := s.spec(t)
	if err != nil {
		return nil, err
	}
	exprs := make([]string, len(cols))
	for i, c := range cols {
		exprs[i] = "toFloat64(sum(" + c + "))"
	}
	ptrs := make([]any, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	q := `SELECT ` + strings.Join(exprs, ", ") + ` FROM ` + s.table(sp) + ` WHERE _partition_id = ?`
	if err := s.read.QueryRow(s.rctx(ctx), q, partitionID(day)).Scan(ptrs...); err != nil {
		return nil, fmt.Errorf("summing %s: %w", sp.name, err)
	}
	return out, nil
}

// SumSet adds up what a count can't tell of a Set.
func (s *Store) SumSet(ctx context.Context, set flowdata.Set) ([]float64, error) {
	var q string
	switch set {
	case flowdata.SetFirstSeen:
		q = `SELECT toFloat64(sum(toUnixTimestamp(f))), toFloat64(sum(toUnixTimestamp(l))) FROM (SELECT min(first_seen) f, max(last_seen) l FROM ` + s.qual(tblSeen) + ` GROUP BY mac, dimension, value)`
	case flowdata.SetASNOwners:
		q = `SELECT toFloat64(sum(a)) FROM (SELECT asn a FROM ` + s.qual(tblASN) + ` GROUP BY asn)`
	default:
		return nil, nil
	}
	rows, err := s.read.Query(s.rctx(ctx), q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	n := len(rows.Columns())
	out := make([]float64, n)
	ptrs := make([]any, n)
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
	if err := s.owned(); err != nil {
		return err
	}
	s.mu.Lock()
	var gone []period
	for p := range s.topBuilt {
		if !p.start().Before(from) {
			gone = append(gone, p)
			delete(s.topBuilt, p)
			delete(s.topDirty, p)
		}
	}
	s.mu.Unlock()
	for _, p := range gone {
		if err := s.write.Exec(ctx, `DELETE FROM `+s.qual(tblBuilt)+` WHERE granularity = ? AND period = `+micro(p.start()), p.gran); err != nil {
			return fmt.Errorf("noting built Top Remote IPs: %w", err)
		}
	}
	for _, st := range states {
		at := "now64(6, 'UTC')"
		if st.Dirty {
			at = micro(st.Period.Add(-time.Hour))
		}
		if err := s.write.Exec(ctx, `INSERT INTO `+s.qual(tblBuilt)+` (granularity, period, built_at) SELECT ?, `+micro(st.Period)+`, `+at, st.Granularity); err != nil {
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
