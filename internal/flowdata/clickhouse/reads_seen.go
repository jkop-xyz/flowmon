package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// First-seen and search reads. first_seen is an AggregatingMergeTree keyed by (mac,
// dimension, value) whose first_seen is a min and last_seen a max column. A recorded time
// can only move earlier (first) or later (last), so "the first time is recorded once and
// never moves later" holds by construction, and an insert never has to read before it
// writes. Reads GROUP BY the key, so rows the server has not merged yet are combined
// exactly. (A ReplacingMergeTree or argMin per row would need the insert to compare first.)

// seenDeviceExpr is the Device col's MAC counts as: merged into its target, and none (an
// empty string) for no MAC or a router hop. MACs hold only hex digits and colons.
func seenDeviceExpr(d flowdata.Devices, col string) string {
	notRouter := `1`
	if len(d.Routers) > 0 {
		list := make([]string, len(d.Routers))
		for i, m := range d.Routers {
			list[i] = `'` + m.String() + `'`
		}
		sort.Strings(list)
		notRouter = col + ` NOT IN (` + strings.Join(list, ", ") + `)`
	}
	merged := col
	if len(d.Merged) > 0 {
		pairs := make([]string, 0, len(d.Merged))
		for m, into := range d.Merged {
			pairs = append(pairs, `'`+m.String()+`', '`+into.String()+`'`)
		}
		sort.Strings(pairs)
		merged = `transform(` + col + `, [` + strings.Join(evens(pairs), ", ") + `], [` + strings.Join(odds(pairs), ", ") + `], ` + col + `)`
	}
	return `if(` + col + ` != '' AND ` + notRouter + `, ` + merged + `, '')`
}

// evens and odds split "'from', 'to'" pairs into the two lists transform takes.
func evens(pairs []string) []string { return pairHalf(pairs, 0) }
func odds(pairs []string) []string  { return pairHalf(pairs, 1) }

func pairHalf(pairs []string, i int) []string {
	out := make([]string, len(pairs))
	for n, p := range pairs {
		out[n] = strings.SplitN(p, ", ", 2)[i]
	}
	return out
}

// ephemeralPortsFrom is the lowest port an operating system picks for an outgoing connection.
const ephemeralPortsFrom = 32768

// ObserveSeen returns what each Device did in the buckets of granularity g in [from, to),
// with the first and last bucket it did it in. SeenFromFlows reads raw Flows over [from, to)
// whatever g is.
func (s *Store) ObserveSeen(ctx context.Context, src flowdata.SeenSource, g flowdata.Granularity, from, to time.Time, devs flowdata.Devices) ([]flowdata.Seen, error) {
	var a args
	var q string
	switch src {
	case flowdata.SeenFromFlows:
		// Directions 1 and 2 are Flows between a Local Host and the internet. By
		// flow.ServicePort the Device's port is the Service Port exactly when it is
		// non-zero and the lower of the two. From the ephemeral range up neither end is a
		// service (peer-to-peer, WebRTC), so the lower one is noise.
		dev := seenDeviceExpr(devs, "local_mac")
		q = `SELECT ` + dev + ` AS mac, 'inbound_port' AS dim,
				concat(toString(local_port), '/', multiIf(protocol = 6, 'tcp', protocol = 17, 'udp', protocol = 132, 'sctp', toString(protocol))) AS value,
				toStartOfMinute(min(end_ts)) AS first, toStartOfMinute(max(end_ts)) AS last
			FROM ` + s.table(specByTable[flowdata.TableFlows]) + `
			WHERE end_ts >= ` + a.time(from) + ` AND end_ts < ` + a.time(to) + ` AND direction IN (1, 2)
				AND local_mac != '' AND local_port > 0 AND local_port < peer_port AND local_port < ` + strconv.Itoa(ephemeralPortsFrom) + `
			GROUP BY mac, value HAVING mac != '' ORDER BY mac, value`
	case flowdata.SeenFromDomains:
		t := flowdata.TableDomainMinute
		if g == flowdata.Hour {
			t = flowdata.TableDomainHour
		}
		q = `SELECT ` + seenDeviceExpr(devs, "local_mac") + ` AS mac, 'domain' AS dim, registrable AS value, min(bucket) AS first, max(bucket) AS last
			FROM ` + s.table(specByTable[t]) + `
			WHERE bucket >= ` + a.time(from) + ` AND bucket < ` + a.time(to) + ` AND registrable != ''
			GROUP BY mac, value HAVING mac != '' ORDER BY mac, value`
	default:
		t := flowdata.TableRollupMinute
		if g == flowdata.Hour {
			t = flowdata.TableRollupHour
		}
		dev := seenDeviceExpr(devs, "local_mac")
		window := func() string {
			return `bucket >= ` + a.time(from) + ` AND bucket < ` + a.time(to) + ` AND peer_kind = 1`
		}
		tbl := s.table(specByTable[t])
		q = `SELECT mac, dim, value, min(bucket) AS first, max(bucket) AS last FROM (
				SELECT ` + dev + ` AS mac, 'asn' AS dim, toString(peer_asn) AS value, bucket FROM ` + tbl + ` WHERE ` + window() + ` AND peer_asn != 0
				UNION ALL
				SELECT ` + dev + ` AS mac, 'country' AS dim, peer_country AS value, bucket FROM ` + tbl + ` WHERE ` + window() + ` AND peer_country != ''
			) GROUP BY mac, dim, value HAVING mac != '' ORDER BY mac, dim, value`
	}
	rows, err := s.read.Query(s.rctx(ctx), q, []any(a)...)
	if err != nil {
		return nil, fmt.Errorf("first-seen from %s: %w", src, err)
	}
	defer rows.Close()
	var out []flowdata.Seen
	for rows.Next() {
		var o flowdata.Seen
		var dim string
		if err := rows.Scan(&o.MAC, &dim, &o.Value, &o.FirstSeen, &o.LastSeen); err != nil {
			return nil, err
		}
		o.Dimension, o.FirstSeen, o.LastSeen = flowdata.SeenDimension(dim), o.FirstSeen.UTC(), o.LastSeen.UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}

// OldestRollup returns the start of the oldest hour Rollup, zero when there is none.
func (s *Store) OldestRollup(ctx context.Context) (time.Time, error) {
	var oldest time.Time
	var n uint64
	err := s.read.QueryRow(s.rctx(ctx), `SELECT count(), min(bucket) FROM `+s.table(specByTable[flowdata.TableRollupHour])).Scan(&n, &oldest)
	if err != nil || n == 0 {
		return time.Time{}, err
	}
	return oldest.UTC(), nil
}

const seenChunk = 200

// UnseenOf returns those of obs that have no first-seen row yet, and which of their
// Devices have a row first seen at or before knownBy: a Device that is newer is a new
// Device, and what it does first is not news.
func (s *Store) UnseenOf(ctx context.Context, obs []flowdata.Seen, knownBy time.Time) (unseen []flowdata.Seen, known map[string]bool, err error) {
	known = map[string]bool{}
	have := map[[3]string]bool{}
	tbl := s.qual(tblSeen)
	for i := 0; i < len(obs); i += seenChunk {
		chunk := obs[i:min(i+seenChunk, len(obs))]
		var a args
		tuples := make([]string, len(chunk))
		for j, o := range chunk {
			tuples[j] = "(" + a.add(o.MAC) + ", " + a.add(string(o.Dimension)) + ", " + a.add(o.Value) + ")"
		}
		rows, err := s.read.Query(s.rctx(ctx), `SELECT mac, dimension, value FROM `+tbl+` WHERE (mac, dimension, value) IN (`+strings.Join(tuples, ", ")+`) GROUP BY mac, dimension, value`, []any(a)...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var k [3]string
			if err := rows.Scan(&k[0], &k[1], &k[2]); err != nil {
				rows.Close()
				return nil, nil, err
			}
			have[k] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		rows.Close()
	}
	macs := map[string]bool{}
	list := []string{}
	for _, o := range obs {
		if !macs[o.MAC] {
			macs[o.MAC] = true
			list = append(list, o.MAC)
		}
	}
	for i := 0; i < len(list); i += seenChunk {
		var a args
		chunk := list[i:min(i+seenChunk, len(list))]
		in := a.in("mac", chunk)
		rows, err := s.read.Query(s.rctx(ctx), `SELECT mac FROM `+tbl+` WHERE `+in+` GROUP BY mac HAVING min(first_seen) <= `+a.time(knownBy), []any(a)...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var m string
			if err := rows.Scan(&m); err != nil {
				rows.Close()
				return nil, nil, err
			}
			known[m] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		rows.Close()
	}
	for _, o := range obs {
		if !have[[3]string{o.MAC, string(o.Dimension), o.Value}] {
			unseen = append(unseen, o)
		}
	}
	return unseen, known, nil
}

// SeenOf lists what a Device did for the first time, newest first, with the rows of the
// MACs merged into it. limit 0 returns all.
func (s *Store) SeenOf(ctx context.Context, mac string, merged []string, limit int) ([]flowdata.Seen, error) {
	var a args
	q := `SELECT dimension, value, min(first_seen) AS first, max(last_seen) AS last FROM ` + s.qual(tblSeen) + `
		WHERE ` + a.in("mac", append([]string{mac}, merged...)) + `
		GROUP BY dimension, value ORDER BY first DESC, dimension, value`
	if limit > 0 {
		q += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := s.read.Query(s.rctx(ctx), q, []any(a)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []flowdata.Seen{}
	for rows.Next() {
		o := flowdata.Seen{MAC: mac}
		var dim string
		if err := rows.Scan(&dim, &o.Value, &o.FirstSeen, &o.LastSeen); err != nil {
			return nil, err
		}
		o.Dimension, o.FirstSeen, o.LastSeen = flowdata.SeenDimension(dim), o.FirstSeen.UTC(), o.LastSeen.UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}

// SeenRemote reports whether ip was ever a Remote IP in the Top Remote IPs, with the
// country and ASN its Flows were stored with.
func (s *Store) SeenRemote(ctx context.Context, ip netip.Addr) (flowdata.RemoteSighting, bool, error) {
	var r flowdata.RemoteSighting
	var n uint64
	var last time.Time
	ipText := ip.Unmap().String()
	err := s.read.QueryRow(s.rctx(ctx), `SELECT count(), max(peer_country), max(peer_asn), max(period) FROM (
			SELECT peer_country, peer_asn, period FROM `+s.table(specByTable[flowdata.TableTopRemoteHour])+` WHERE remote_ip = ?
			UNION ALL
			SELECT peer_country, peer_asn, period FROM `+s.table(specByTable[flowdata.TableTopRemoteDay])+` WHERE remote_ip = ?)`,
		ipText, ipText).Scan(&n, &r.Country, &r.ASN, &last)
	if err != nil || n == 0 {
		return flowdata.RemoteSighting{}, false, err
	}
	r.LastSeen = last.UTC()
	r.ASNOrg = s.ASNName(r.ASN)
	return r, true, nil
}

// SearchDomains returns up to limit Registrable Domains containing needle, the busiest
// first, from the hourly Domain Rollups.
func (s *Store) SearchDomains(ctx context.Context, needle string, limit int) ([]flowdata.DomainHit, error) {
	var a args
	n := strings.ToLower(needle)
	q := `SELECT registrable, sum(bytes_rx + bytes_tx) AS b FROM ` + s.table(specByTable[flowdata.TableDomainHour]) + `
		WHERE registrable != '' AND position(registrable, ` + a.add(n) + `) > 0 GROUP BY registrable
		ORDER BY registrable = ` + a.add(n) + ` DESC, startsWith(registrable, ` + a.add(n) + `) DESC, b DESC, registrable LIMIT ` + strconv.Itoa(max(limit, 0))
	rows, err := s.read.Query(s.rctx(ctx), q, []any(a)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flowdata.DomainHit
	for rows.Next() {
		var h flowdata.DomainHit
		if err := rows.Scan(&h.Domain, &h.Bytes); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SearchDNSNames returns up to limit names looked up since since that contain needle, from
// the DNS Names. They count by the UTC day: since counts from the start of its day.
func (s *Store) SearchDNSNames(ctx context.Context, needle string, since time.Time, limit int) ([]flowdata.DNSNameHit, error) {
	var a args
	n, from := strings.ToLower(needle), since.UTC().Format(time.DateOnly)
	names := s.qual(tblDNSNames)
	// A name counts for itself, and for its Registrable Domain when that is another name.
	q := `SELECT v, sum(lookups) AS c, sum(blocked) FROM (
			SELECT name AS v, lookups, blocked FROM ` + names + ` WHERE day >= toDate(` + a.add(from) + `) AND position(name, ` + a.add(n) + `) > 0
			UNION ALL
			SELECT registrable AS v, lookups, blocked FROM ` + names + ` WHERE day >= toDate(` + a.add(from) + `) AND registrable != name AND position(registrable, ` + a.add(n) + `) > 0)
		WHERE v != '' GROUP BY v
		ORDER BY v = ` + a.add(n) + ` DESC, startsWith(v, ` + a.add(n) + `) DESC, c DESC, v LIMIT ` + strconv.Itoa(max(limit, 0))
	rows, err := s.read.Query(s.rctx(ctx), q, []any(a)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flowdata.DNSNameHit
	for rows.Next() {
		var h flowdata.DNSNameHit
		var lookups, blocked uint64
		if err := rows.Scan(&h.Name, &lookups, &blocked); err != nil {
			return nil, err
		}
		h.Lookups, h.Blocked = int(lookups), int(blocked)
		out = append(out, h)
	}
	return out, rows.Err()
}
