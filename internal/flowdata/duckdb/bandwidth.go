package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// sourceForStep picks the coarsest store whose buckets are no larger than step.
func sourceForStep(step time.Duration) flowdata.Source {
	switch {
	case step < time.Minute:
		return flowdata.SourceRaw
	case step < time.Hour:
		return flowdata.SourceMinute
	}
	return flowdata.SourceHour
}

// Bandwidth returns Network Totals per time bucket: inbound (received from Remote IPs),
// outbound (sent to Remote IPs) and internal (sent to Local Hosts). Each Flow's bytes are
// spread evenly over its duration, so a long download doesn't show up as a single spike
// when its record arrives. Short steps are answered from raw Flows, longer ones from
// minute or hour Rollups.
func (s *Store) Bandwidth(ctx context.Context, q flowdata.BandwidthQuery) (flowdata.BandwidthResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.BandwidthResult{}, flowdata.ErrInvalidRange
	}
	if q.MaxPoints <= 0 {
		q.MaxPoints = 300
	}
	step := flowdata.StepFor(q.To.Sub(q.From), q.MaxPoints)
	source := sourceForStep(step)
	if source == flowdata.SourceRaw && q.To.Sub(q.From) > flowdata.MaxRawRange {
		source = flowdata.SourceMinute
		step = time.Minute
	}
	from := q.From.UTC().Truncate(step)
	to := q.To.UTC()

	res := flowdata.BandwidthResult{From: from, To: to, Step: step, StepS: step.Seconds(), Source: source}
	buckets := map[int64]int{} // bucket start (Unix seconds) → index in res.Points
	for t := from; t.Before(to); t = t.Add(step) {
		buckets[t.Unix()] = len(res.Points)
		res.Points = append(res.Points, flowdata.BandwidthPoint{Time: t})
	}

	if source != flowdata.SourceRaw {
		return res, s.bandwidthFromRollups(ctx, &res, buckets, q.Exporter)
	}

	tables := s.tablesFor(from, to)
	if len(tables) == 0 {
		return res, nil
	}

	where := `end_ts >= $1 AND start_ts < $2 AND direction IN (1, 2, 3)`
	args := []any{from, to}
	if q.Exporter.IsValid() {
		where += ` AND exporter = $3`
		args = append(args, q.Exporter.String())
	}
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf(`SELECT start_ts, end_ts, bytes, direction, coalesce(sampling_rate, 0) > 1 AS sampled FROM %s WHERE %s`, t, where))
	}
	stepSQL := fmt.Sprintf("INTERVAL %d SECOND", int64(step.Seconds()))

	// For every Flow, one row per bucket it overlaps, carrying the share of its bytes that
	// falls in that bucket. Flows with no duration put all their bytes in their end bucket.
	sql := fmt.Sprintf(`
WITH f AS (%[1]s),
b AS (
	SELECT direction, bytes, sampled, start_ts, end_ts,
		unnest(generate_series(
			time_bucket(%[2]s, greatest(start_ts, $1::TIMESTAMP)),
			least(end_ts, $2::TIMESTAMP - INTERVAL 1 MICROSECOND),
			%[2]s)) AS bucket
	FROM f
),
s AS (
	SELECT bucket, direction, sampled,
		CASE WHEN end_ts <= start_ts THEN bytes::DOUBLE
		ELSE bytes::DOUBLE
			* (epoch_us(least(end_ts, bucket + %[2]s)) - epoch_us(greatest(start_ts, bucket)))
			/ (epoch_us(end_ts) - epoch_us(start_ts))
		END AS bytes
	FROM b
)
SELECT bucket, direction, sum(bytes), sum(CASE WHEN sampled THEN bytes ELSE 0 END)
FROM s
GROUP BY bucket, direction`, strings.Join(parts, "\nUNION ALL\n"), stepSQL)

	rows, err := s.db.QueryContext(ctx, sql, args...)
	if err != nil {
		return flowdata.BandwidthResult{}, fmt.Errorf("bandwidth query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var bucket time.Time
		var direction uint8
		var bytes, estimated float64
		if err := rows.Scan(&bucket, &direction, &bytes, &estimated); err != nil {
			return flowdata.BandwidthResult{}, err
		}
		i, ok := buckets[bucket.UTC().Unix()]
		if !ok {
			continue
		}
		p := &res.Points[i]
		bps := bytes * 8 / step.Seconds()
		if estimated > 0 {
			p.EstimatedBps += estimated * 8 / step.Seconds()
			res.EstimatedBytes += estimated
		}
		switch flow.Direction(direction) {
		case flow.DirectionInbound:
			p.InboundBps += bps
		case flow.DirectionOutbound:
			p.OutboundBps += bps
		case flow.DirectionInternal:
			p.InternalBps += bps
		}
	}
	return res, rows.Err()
}

func (s *Store) bandwidthFromRollups(ctx context.Context, res *flowdata.BandwidthResult, buckets map[int64]int, exporter netip.Addr) error {
	g := flowdata.Minute
	if res.Source == flowdata.SourceHour {
		g = flowdata.Hour
	}
	tables := s.rollupTablesFor(g, res.From, res.To)
	if len(tables) == 0 {
		return nil
	}
	where := `bucket >= $1 AND bucket < $2`
	args := []any{res.From, res.To}
	if exporter.IsValid() {
		where += ` AND exporter = $3`
		args = append(args, exporter.String())
	}
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf(`SELECT bucket, peer_kind, bytes_rx, bytes_tx, estimated_rx, estimated_tx FROM %s WHERE %s`, t, where))
	}
	query := fmt.Sprintf(`
SELECT time_bucket(INTERVAL %d SECOND, bucket) AS b,
	sum(CASE WHEN peer_kind = 1 THEN bytes_rx ELSE 0 END),
	sum(CASE WHEN peer_kind = 1 THEN bytes_tx ELSE 0 END),
	sum(CASE WHEN peer_kind = 2 THEN bytes_tx ELSE 0 END),
	sum(CASE WHEN peer_kind = 1 THEN estimated_rx + estimated_tx WHEN peer_kind = 2 THEN estimated_tx ELSE 0 END)
FROM (%s) GROUP BY b`, int64(res.Step.Seconds()), strings.Join(parts, "\nUNION ALL\n"))

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("bandwidth query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var b time.Time
		var in, out, internal, estimated float64
		if err := rows.Scan(&b, &in, &out, &internal, &estimated); err != nil {
			return err
		}
		i, ok := buckets[b.UTC().Unix()]
		if !ok {
			continue
		}
		perSecond := 8 / res.Step.Seconds()
		res.Points[i].InboundBps += in * perSecond
		res.Points[i].OutboundBps += out * perSecond
		res.Points[i].InternalBps += internal * perSecond
		res.Points[i].EstimatedBps += estimated * perSecond
		res.EstimatedBytes += estimated
	}
	return rows.Err()
}
