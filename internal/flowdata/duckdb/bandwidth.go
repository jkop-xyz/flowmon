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

// Bandwidth returns Network Totals per time bucket: inbound (received from Remote IPs),
// outbound (sent to Remote IPs) and internal (sent to Local Hosts). Each Flow's bytes are
// spread evenly over its duration, so a long download doesn't show up as a single spike
// when its record arrives. Short steps are answered from raw Flows while those still hold
// the range, others from minute or hour Rollups.
func (s *Store) Bandwidth(ctx context.Context, q flowdata.BandwidthQuery) (flowdata.BandwidthResult, error) {
	res, err := flowdata.NewBandwidth(ctx, s, q)
	if err != nil {
		return flowdata.BandwidthResult{}, err
	}
	from, to, step := res.From, res.To, res.Step

	if res.Source != flowdata.SourceRaw {
		return res, s.bandwidthFromRollups(ctx, &res, q.Exporter)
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
		var in, out, internal float64
		switch flow.Direction(direction) {
		case flow.DirectionInbound:
			in = bytes
		case flow.DirectionOutbound:
			out = bytes
		case flow.DirectionInternal:
			internal = bytes
		}
		res.Add(bucket.UTC(), in, out, internal, estimated)
	}
	return res, rows.Err()
}

func (s *Store) bandwidthFromRollups(ctx context.Context, res *flowdata.BandwidthResult, exporter netip.Addr) error {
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
		res.Add(b.UTC(), in, out, internal, estimated)
	}
	return rows.Err()
}
