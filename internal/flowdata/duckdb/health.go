package duckdb

import (
	"context"
	"fmt"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// LatestHealth returns each device's latest minute of readings ("" for every device's).
// Boot is left nil: when a device booted is state (flowstore.Boots).
func (s *Store) LatestHealth(ctx context.Context, source string) (map[string]flowdata.HealthNow, error) {
	q := `SELECT h.source, h.bucket, h.metric, h.value FROM health_minute h
		JOIN (SELECT source, max(bucket) AS bucket FROM health_minute GROUP BY source) l USING (source, bucket)`
	var args []any
	if source != "" {
		q += ` WHERE h.source = ?`
		args = append(args, source)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]flowdata.HealthNow{}
	for rows.Next() {
		var src, metric string
		var at time.Time
		var v float64
		if err := rows.Scan(&src, &at, &metric, &v); err != nil {
			return nil, err
		}
		n, ok := out[src]
		if !ok {
			n = flowdata.HealthNow{At: at.UTC(), Metrics: map[string]float64{}}
		}
		n.Metrics[metric] = v
		out[src] = n
	}
	return out, rows.Err()
}

// HealthSeries returns a device's readings over [from, to), and how wide the buckets are: a
// minute for ranges under a day, an hour otherwise or where the minutes are gone
// (flowdata.HealthGranularity). Buckets without a poll are left out.
func (s *Store) HealthSeries(ctx context.Context, source string, from, to time.Time) ([]flowdata.HealthPoint, time.Duration, error) {
	if !to.After(from) || to.Sub(from) > flowdata.MaxRange {
		return nil, 0, flowdata.ErrInvalidRange
	}
	g, err := flowdata.HealthGranularity(ctx, s, from, to)
	if err != nil {
		return nil, 0, err
	}
	q := `SELECT bucket, metric, value FROM health_minute WHERE source = ? AND bucket >= ? AND bucket < ?`
	if g == flowdata.Hour {
		q = `SELECT bucket, metric, total / n FROM health_hour WHERE source = ? AND bucket >= ? AND bucket < ?`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY bucket`, source, from.UTC().Truncate(g.Bucket()), to.UTC())
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []flowdata.HealthPoint{}
	for rows.Next() {
		var t time.Time
		var metric string
		var v float64
		if err := rows.Scan(&t, &metric, &v); err != nil {
			return nil, 0, err
		}
		t = t.UTC()
		if len(out) == 0 || !out[len(out)-1].T.Equal(t) {
			out = append(out, flowdata.HealthPoint{T: t, Metrics: map[string]float64{}})
		}
		out[len(out)-1].Metrics[metric] = v
	}
	return out, g.Bucket(), rows.Err()
}

// WriteHealth records a poll's readings in its minute and hour (series.HealthWriter). A
// second poll in the same minute (polls drift) is dropped, so the minute and the hour's
// mean count it once.
func (s *Store) WriteHealth(ctx context.Context, h series.Health) error {
	s.file.Lock()
	defer s.file.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	minute, hour := h.At.UTC().Truncate(time.Minute), h.At.UTC().Truncate(time.Hour)
	var already int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM health_minute WHERE bucket = ? AND source = ?`, minute, h.Source).Scan(&already); err != nil {
		return err
	}
	if already > 0 {
		return nil
	}
	for name, v := range h.Metrics {
		if _, err := tx.ExecContext(ctx, `INSERT INTO health_minute VALUES (?, ?, ?, ?)`, minute, h.Source, name, v); err != nil {
			return fmt.Errorf("saving health: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO health_hour VALUES (?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT (bucket, source, metric) DO UPDATE SET total = health_hour.total + excluded.total, n = health_hour.n + 1,
				lo = least(health_hour.lo, excluded.lo), hi = greatest(health_hour.hi, excluded.hi)`, hour, h.Source, name, v, v, v); err != nil {
			return fmt.Errorf("saving health: %w", err)
		}
	}
	return tx.Commit()
}
