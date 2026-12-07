package flowstore

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// First-seen (ADR 0006): for each Device, when it first did each thing: talked to an ASN
// Owner or a country, used a Registrable Domain, or received traffic on a Service Port.
// The notification detector fills it from Rollups once they are behind the Watermark;
// the Device page reads it.

// SeenDimension is what a first-seen row is about.
type SeenDimension string

// The dimensions. The values are stored.
const (
	SeenASN         SeenDimension = "asn"
	SeenCountry     SeenDimension = "country"
	SeenDomain      SeenDimension = "domain"
	SeenInboundPort SeenDimension = "inbound_port"
)

// SeenSource is the set of Rollup tables first-seen is read from.
type SeenSource string

// The sources. Domain Rollups are kept apart from the others (ADR 0005).
const (
	SeenFromRollups SeenSource = "rollups"
	SeenFromDomains SeenSource = "domains"
	// SeenFromFlows reads raw Flows, for what Rollups can't say: which end's port is the
	// service. Only inbound_port comes from it, and only as far back as raw retention.
	SeenFromFlows SeenSource = "flows"
)

// Seen is one thing a Device did, in a range or in storage.
type Seen struct {
	// MAC is the Device, after merges. Router MACs and traffic without a MAC are left out.
	MAC       string
	Dimension SeenDimension
	// Value is the ASN number, the ISO country code, the Registrable Domain, or the
	// Service Port as "22/tcp".
	Value     string
	FirstSeen time.Time
	LastSeen  time.Time
}

func (s Seen) key() [3]string { return [3]string{s.MAC, string(s.Dimension), s.Value} }

// deviceOf is the Device a Rollup row's MAC counts as: merged into its target, and none
// for a router hop.
const deviceOf = `CASE WHEN r.local_mac <> '' AND r.local_mac NOT IN (SELECT mac FROM router_macs)
	THEN coalesce(dm.into_mac, r.local_mac) ELSE '' END`

// ephemeralPortsFrom is the lowest port an operating system picks for an outgoing connection.
const ephemeralPortsFrom = 32768

// protocolName is a Service Port's protocol as written in a first-seen value.
const protocolName = `CASE r.protocol WHEN 6 THEN 'tcp' WHEN 17 THEN 'udp' WHEN 132 THEN 'sctp' ELSE cast(r.protocol AS VARCHAR) END`

// ObserveSeen returns what each Device did in the buckets of granularity g in [from, to),
// with the first and last bucket it did it in. SeenFromFlows reads raw Flows over [from, to)
// whatever g is.
func (s *Store) ObserveSeen(ctx context.Context, src SeenSource, g Granularity, from, to time.Time) ([]Seen, error) {
	from, to = from.UTC(), to.UTC()
	if src == SeenFromFlows {
		return s.observeInboundPorts(ctx, from, to)
	}
	var tables []string
	if src == SeenFromDomains {
		s.mu.Lock()
		for name := range s.domainRollups {
			if tg, p, ok := parseDomainTable(name); ok && tg == g && p.Before(to) && g.periodEnd(p).After(from) {
				tables = append(tables, name)
			}
		}
		s.mu.Unlock()
		sort.Strings(tables)
	} else {
		tables = s.rollupTablesFor(g, from, to)
	}
	if len(tables) == 0 {
		return nil, nil
	}
	union := make([]string, len(tables))
	for i, t := range tables {
		union[i] = `SELECT * FROM ` + t + ` WHERE bucket >= $1 AND bucket < $2`
	}
	rollup := `(` + strings.Join(union, ` UNION ALL `) + `)`
	var query string
	if src == SeenFromDomains {
		query = `SELECT ` + deviceOf + ` AS mac, 'domain' AS dim, r.registrable AS value, min(r.bucket) AS first, max(r.bucket) AS last
			FROM ` + rollup + ` r LEFT JOIN device_merges dm ON dm.mac = r.local_mac WHERE r.registrable <> '' GROUP BY 1, 2, 3`
	} else {
		query = `SELECT ` + deviceOf + ` AS mac, d.dim, d.value, min(r.bucket) AS first, max(r.bucket) AS last
			FROM ` + rollup + ` r LEFT JOIN device_merges dm ON dm.mac = r.local_mac,
			LATERAL (
				SELECT 'asn' AS dim, cast(r.peer_asn AS VARCHAR) AS value WHERE r.peer_kind = 1 AND r.peer_asn <> 0
				UNION ALL SELECT 'country', r.peer_country WHERE r.peer_kind = 1 AND r.peer_country <> ''
			) d GROUP BY 1, 2, 3`
	}
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (`+query+`) WHERE mac <> '' ORDER BY 1, 2, 3`, from, to)
	if err != nil {
		return nil, fmt.Errorf("first-seen from %s: %w", src, err)
	}
	defer rows.Close()
	var out []Seen
	for rows.Next() {
		var o Seen
		var dim string
		if err := rows.Scan(&o.MAC, &dim, &o.Value, &o.FirstSeen, &o.LastSeen); err != nil {
			return nil, err
		}
		o.Dimension, o.FirstSeen, o.LastSeen = SeenDimension(dim), o.FirstSeen.UTC(), o.LastSeen.UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}

// observeInboundPorts finds Service Ports a Device received connections on: Flows with an
// internet peer whose Service Port is the Device's own port. Rollups can't tell, because
// their Service Port ignores which end it is on, so a Device browsing HTTPS has 443 there too.
func (s *Store) observeInboundPorts(ctx context.Context, from, to time.Time) ([]Seen, error) {
	tables := s.tablesFor(from, to)
	if len(tables) == 0 {
		return nil, nil
	}
	union := make([]string, len(tables))
	for i, t := range tables {
		// Directions 1 and 2 are Flows between a Local Host and the internet. By
		// flow.ServicePort the Device's port is the Service Port exactly when it is
		// non-zero and the lower of the two. Ports from 32768 up are where Linux, Windows
		// and macOS pick ephemeral ports, so between two of those (peer-to-peer, WebRTC)
		// neither end is a service and the lower one is noise.
		union[i] = `SELECT local_mac, protocol, local_port, end_ts FROM ` + t + ` WHERE end_ts >= $1 AND end_ts < $2 AND direction IN (1, 2)
			AND local_mac <> '' AND local_port > 0 AND local_port < peer_port AND local_port < ` + strconv.Itoa(ephemeralPortsFrom)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (SELECT `+deviceOf+` AS mac, cast(r.local_port AS VARCHAR) || '/' || `+protocolName+` AS value,
		date_trunc('minute', min(r.end_ts)) AS first, date_trunc('minute', max(r.end_ts)) AS last
		FROM (`+strings.Join(union, ` UNION ALL `)+`) r LEFT JOIN device_merges dm ON dm.mac = r.local_mac
		GROUP BY 1, 2) WHERE mac <> '' ORDER BY 1, 2`, from.UTC(), to.UTC())
	if err != nil {
		return nil, fmt.Errorf("first-seen inbound ports: %w", err)
	}
	defer rows.Close()
	var out []Seen
	for rows.Next() {
		o := Seen{Dimension: SeenInboundPort}
		if err := rows.Scan(&o.MAC, &o.Value, &o.FirstSeen, &o.LastSeen); err != nil {
			return nil, err
		}
		o.FirstSeen, o.LastSeen = o.FirstSeen.UTC(), o.LastSeen.UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}

// OldestRollup returns the start of the oldest hour Rollup, zero when there is none.
func (s *Store) OldestRollup(ctx context.Context) (time.Time, error) {
	s.mu.Lock()
	var tables []string
	for name := range s.rollups {
		if strings.HasPrefix(name, "rollup_hour_") {
			tables = append(tables, name)
		}
	}
	s.mu.Unlock()
	sort.Strings(tables)
	for _, t := range tables {
		var oldest *time.Time
		if err := s.db.QueryRowContext(ctx, `SELECT min(bucket) FROM `+t).Scan(&oldest); err != nil {
			return time.Time{}, err
		}
		if oldest != nil {
			return oldest.UTC(), nil
		}
	}
	return time.Time{}, nil
}

const seenChunk = 200

// UnseenOf returns those of obs that have no first-seen row yet, and which of their
// Devices have a row first seen at or before knownBy: a Device that is newer is a new
// Device, and what it does first is not news.
func (s *Store) UnseenOf(ctx context.Context, obs []Seen, knownBy time.Time) (unseen []Seen, known map[string]bool, err error) {
	known = map[string]bool{}
	have := map[[3]string]bool{}
	for i := 0; i < len(obs); i += seenChunk {
		chunk := obs[i:min(i+seenChunk, len(obs))]
		args := make([]any, 0, 3*len(chunk))
		tuples := make([]string, len(chunk))
		for j, o := range chunk {
			tuples[j] = "(?, ?, ?)"
			args = append(args, o.MAC, string(o.Dimension), o.Value)
		}
		if err := s.scanSeen(ctx, `SELECT mac, dimension, value FROM first_seen WHERE (mac, dimension, value) IN (`+strings.Join(tuples, ", ")+`)`, args,
			func(k [3]string) { have[k] = true }); err != nil {
			return nil, nil, err
		}
	}
	macs := map[string]bool{}
	for _, o := range obs {
		macs[o.MAC] = true
	}
	list := make([]string, 0, len(macs))
	for m := range macs {
		list = append(list, m)
	}
	for i := 0; i < len(list); i += seenChunk {
		chunk := list[i:min(i+seenChunk, len(list))]
		args := make([]any, len(chunk))
		marks := make([]string, len(chunk))
		for j, m := range chunk {
			args[j], marks[j] = m, "?"
		}
		if err := s.scanSeen(ctx, `SELECT mac, '', '' FROM first_seen WHERE mac IN (`+strings.Join(marks, ", ")+`) GROUP BY mac HAVING min(first_seen) <= ?`, append(args, knownBy.UTC()),
			func(k [3]string) { known[k[0]] = true }); err != nil {
			return nil, nil, err
		}
	}
	for _, o := range obs {
		if !have[o.key()] {
			unseen = append(unseen, o)
		}
	}
	return unseen, known, nil
}

func (s *Store) scanSeen(ctx context.Context, query string, args []any, each func([3]string)) error {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k [3]string
		if err := rows.Scan(&k[0], &k[1], &k[2]); err != nil {
			return err
		}
		each(k)
	}
	return rows.Err()
}

// RecordSeen adds obs: a new row, or an earlier first or later last time on one that exists.
func (s *Store) RecordSeen(ctx context.Context, obs []Seen) error {
	if len(obs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO first_seen VALUES (?, ?, ?, ?, ?) ON CONFLICT (mac, dimension, value) DO UPDATE SET
		first_seen = least(first_seen.first_seen, excluded.first_seen), last_seen = greatest(first_seen.last_seen, excluded.last_seen)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, o := range obs {
		if _, err := stmt.ExecContext(ctx, o.MAC, string(o.Dimension), o.Value, o.FirstSeen.UTC(), o.LastSeen.UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SeenOf lists what a Device did for the first time, newest first, with the rows of the
// MACs merged into it. limit 0 returns all.
func (s *Store) SeenOf(ctx context.Context, mac string, limit int) ([]Seen, error) {
	q := `SELECT $1, f.dimension, f.value, min(f.first_seen), max(f.last_seen) FROM first_seen f
		WHERE f.mac = $1 OR f.mac IN (SELECT mac FROM device_merges WHERE into_mac = $1)
		GROUP BY f.dimension, f.value ORDER BY min(f.first_seen) DESC, f.dimension, f.value`
	if limit > 0 {
		q += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := s.db.QueryContext(ctx, q, mac)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Seen{}
	for rows.Next() {
		var o Seen
		var dim string
		if err := rows.Scan(&o.MAC, &dim, &o.Value, &o.FirstSeen, &o.LastSeen); err != nil {
			return nil, err
		}
		o.Dimension, o.FirstSeen, o.LastSeen = SeenDimension(dim), o.FirstSeen.UTC(), o.LastSeen.UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}
