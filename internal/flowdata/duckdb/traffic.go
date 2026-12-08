package duckdb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// MinuteTraffic returns traffic with the Internet per subject and minute for buckets in
// [from, to), from the minute Rollups. With byPeer each row is one country and ASN of the
// Remote IPs; without, Country and ASN are empty and every subject has one row per
// minute. only restricts it to one subject, "" for all.
func (s *Store) MinuteTraffic(ctx context.Context, kind flowdata.TrafficKind, from, to time.Time, byPeer bool, only string, devs flowdata.Devices) ([]flowdata.TrafficRow, error) {
	tables := s.rollupTablesFor(flowdata.Minute, from, to)
	if len(tables) == 0 {
		return nil, nil
	}
	var subject, filter string
	switch kind {
	case flowdata.TrafficDevice:
		subject = `CASE WHEN r.local_mac <> '' AND r.local_mac NOT IN (SELECT mac FROM router_macs) THEN coalesce(dm.into_mac, r.local_mac) ELSE '' END`
		filter = ` AND subject <> ''`
	case flowdata.TrafficHost:
		subject = `r.local_host`
	case flowdata.TrafficNetwork:
		subject = `'network'`
	default:
		return nil, fmt.Errorf("unknown traffic kind %q", kind)
	}
	peer := `'' AS country, 0 AS asn`
	if byPeer {
		peer = `r.peer_country AS country, r.peer_asn AS asn`
	}
	args := []any{from.UTC(), to.UTC(), uint8(rollup.PeerRemote)}
	if only != "" {
		filter += ` AND subject = $4`
		args = append(args, only)
	}
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf(`SELECT bucket, local_host, local_mac, peer_country, peer_asn, bytes_rx, bytes_tx FROM %s WHERE bucket >= $1 AND bucket < $2 AND peer_kind = $3`, t))
	}
	query := fmt.Sprintf(`
WITH %s, r AS (%s),
t AS (SELECT %s AS subject, r.bucket AS bucket, %s, r.bytes_rx AS rx, r.bytes_tx AS tx FROM r LEFT JOIN device_merges dm ON dm.mac = r.local_mac)
SELECT subject, bucket, country, asn, sum(rx), sum(tx) FROM t WHERE true%s GROUP BY subject, bucket, country, asn ORDER BY subject, bucket`,
		devicesCTE(devs), strings.Join(parts, "\nUNION ALL\n"), subject, peer, filter)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("traffic query: %w", err)
	}
	defer rows.Close()
	var out []flowdata.TrafficRow
	for rows.Next() {
		var r flowdata.TrafficRow
		if err := rows.Scan(&r.Subject, &r.Bucket, &r.Country, &r.ASN, &r.Rx, &r.Tx); err != nil {
			return nil, err
		}
		r.Bucket = r.Bucket.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}
