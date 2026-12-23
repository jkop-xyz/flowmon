package clickhouse

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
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
	if err := s.long.QueryRow(ctx, chconn.Count, q, partitionID(day)).Scan(ptrs...); err != nil {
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
	case flowdata.SetMarkers:
		// Markers are times: a restart must not switch with one behind the data copied.
		q = `SELECT toFloat64(sum(toUnixTimestamp(parseDateTime64BestEffortOrZero(v, 6, 'UTC')))) FROM (SELECT argMax(value, version) v FROM ` + s.qual(tblMarker) + ` GROUP BY key)`
	default:
		return nil, nil
	}
	rows, err := s.long.Query(ctx, chconn.Count, q)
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

// TopRemoteState lists the built Top Remote IPs periods that start in [from, to).
func (s *Store) TopRemoteState(_ context.Context, from, to time.Time) ([]flowdata.TopState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []flowdata.TopState
	for p := range s.topBuilt {
		if st := p.start(); !st.Before(from) && st.Before(to) {
			out = append(out, flowdata.TopState{Granularity: p.gran, Period: st, Dirty: s.topDirty[p]})
		}
	}
	return out, nil
}

// SetTopRemoteState makes the built periods in [from, to) exactly states, with one delete
// and one insert. A stale period is noted as built before its start, so a restart finds the
// Flows that arrived after and marks it stale again. Periods that Flows made stale while
// this ran stay stale.
func (s *Store) SetTopRemoteState(ctx context.Context, from, to time.Time, states []flowdata.TopState) error {
	if err := s.owned(); err != nil {
		return err
	}
	s.mu.Lock()
	before := map[period]bool{}
	for p, d := range s.topDirty {
		if d {
			before[p] = true
		}
	}
	s.mu.Unlock()
	if err := s.long.Exec(ctx, chconn.Delete, `DELETE FROM `+s.qual(tblBuilt)+` WHERE period >= `+micro(from)+` AND period < `+micro(to)); err != nil {
		return fmt.Errorf("noting built Top Remote IPs: %w", err)
	}
	if len(states) > 0 {
		var b strings.Builder
		var args []any
		b.WriteString(`INSERT INTO ` + s.qual(tblBuilt) + ` (granularity, period, built_at) `)
		for i, st := range states {
			at := "now64(6, 'UTC')"
			if st.Dirty {
				at = micro(st.Period.Add(-time.Hour))
			}
			if i > 0 {
				b.WriteString(" UNION ALL ")
			}
			b.WriteString(`SELECT ?, ` + micro(st.Period) + `, ` + at)
			args = append(args, st.Granularity)
		}
		if err := s.write.Exec(ctx, b.String(), args...); err != nil {
			return fmt.Errorf("noting built Top Remote IPs: %w", err)
		}
	}
	if s.beforeStateApply != nil {
		s.beforeStateApply()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	during := map[period]bool{}
	for p, d := range s.topDirty {
		if d && !before[p] {
			during[p] = true
		}
	}
	for p := range s.topBuilt {
		if st := p.start(); !st.Before(from) && st.Before(to) {
			delete(s.topBuilt, p)
			delete(s.topDirty, p)
		}
	}
	for _, st := range states {
		k := period{st.Granularity, st.Period.Unix()}
		s.topBuilt[k] = true
		if st.Dirty || during[k] {
			s.topDirty[k] = true
		}
	}
	return nil
}
