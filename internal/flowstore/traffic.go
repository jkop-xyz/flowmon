package flowstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// TrafficKind says what MinuteTraffic groups by.
type TrafficKind string

// The subjects traffic is counted for.
const (
	// TrafficDevice groups by Device: its MAC, with merged Devices counted as one. Traffic
	// with no MAC, or from a router hop, counts for no Device.
	TrafficDevice TrafficKind = "device"
	// TrafficHost groups by Local Host address.
	TrafficHost TrafficKind = "host"
	// TrafficNetwork counts everything in one subject, "network".
	TrafficNetwork TrafficKind = "network"
)

// TrafficRow is one subject's traffic with the Internet in one minute, optionally split
// by the Remote IPs' country and ASN.
type TrafficRow struct {
	Subject string
	Bucket  time.Time
	Country string
	ASN     uint32
	// Rx is what the subject downloaded, Tx what it uploaded, in bytes.
	Rx, Tx float64
}

// MinuteTraffic returns traffic with the Internet per subject and minute for buckets in
// [from, to), from the minute Rollups. With byPeer each row is one country and ASN of the
// Remote IPs; without, Country and ASN are empty and every subject has one row per
// minute. only restricts it to one subject, "" for all.
func (s *Store) MinuteTraffic(ctx context.Context, kind TrafficKind, from, to time.Time, byPeer bool, only string) ([]TrafficRow, error) {
	tables := s.rollupTablesFor(Minute, from, to)
	if len(tables) == 0 {
		return nil, nil
	}
	var subject, filter string
	switch kind {
	case TrafficDevice:
		subject = `CASE WHEN r.local_mac <> '' AND r.local_mac NOT IN (SELECT mac FROM router_macs) THEN coalesce(dm.into_mac, r.local_mac) ELSE '' END`
		filter = ` AND subject <> ''`
	case TrafficHost:
		subject = `r.local_host`
	case TrafficNetwork:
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
WITH r AS (%s),
t AS (SELECT %s AS subject, r.bucket AS bucket, %s, r.bytes_rx AS rx, r.bytes_tx AS tx FROM r LEFT JOIN device_merges dm ON dm.mac = r.local_mac)
SELECT subject, bucket, country, asn, sum(rx), sum(tx) FROM t WHERE true%s GROUP BY subject, bucket, country, asn ORDER BY subject, bucket`,
		strings.Join(parts, "\nUNION ALL\n"), subject, peer, filter)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("traffic query: %w", err)
	}
	defer rows.Close()
	var out []TrafficRow
	for rows.Next() {
		var r TrafficRow
		if err := rows.Scan(&r.Subject, &r.Bucket, &r.Country, &r.ASN, &r.Rx, &r.Tx); err != nil {
			return nil, err
		}
		r.Bucket = r.Bucket.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}
