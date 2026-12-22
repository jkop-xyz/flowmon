package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// The reads behind the Overview: Bandwidth, Top, UsageNow and MinuteTraffic (#230).
//
// A Rollup row is one batch's share of a key, so the tables hold several rows per key
// until the server merges them. Every query here only sums them, which is exact at any
// time, so none needs FINAL. Time bounds are passed as microseconds, the way the day
// operations pass them.

// at is a time as the SQL of a DateTime64 in UTC.
func at(t time.Time) string {
	return fmt.Sprintf("fromUnixTimestamp64Micro(%d, 'UTC')", t.UTC().UnixMicro())
}

// transformMACs maps col through the merged Devices: a MAC counts as its merge target.
func transformMACs(m map[flow.MAC]flow.MAC, col string) string {
	if len(m) == 0 {
		return col
	}
	pairs := make([][2]string, 0, len(m))
	for k, v := range m {
		pairs = append(pairs, [2]string{`'` + k.String() + `'`, `'` + v.String() + `'`})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i][0] < pairs[j][0] })
	var from, to []string
	for _, p := range pairs {
		from, to = append(from, p[0]), append(to, p[1])
	}
	return fmt.Sprintf(`transform(%s, [%s], [%s], %s)`, col, strings.Join(from, ", "), strings.Join(to, ", "), col)
}

// deviceExpr is the Device col's MAC counts as: merged into its target, and none (an empty
// string) for no MAC or a router hop. MACs come from flow.MAC, so they hold only hex
// digits and colons and are safe as literals.
func deviceExpr(d flowdata.Devices, col string) string {
	notRouter := `1`
	if len(d.Routers) > 0 {
		list := make([]string, len(d.Routers))
		for i, m := range d.Routers {
			list[i] = `'` + m.String() + `'`
		}
		sort.Strings(list)
		notRouter = col + ` NOT IN (` + strings.Join(list, ", ") + `)`
	}
	return fmt.Sprintf(`if(%s != '' AND %s, %s, '')`, col, notRouter, transformMACs(d.Merged, col))
}

func (s *Store) bucketRange(g flowdata.Granularity, from, to time.Time) (table, where string) {
	sp := specByTable[flowdata.TableRollupMinute]
	if g == flowdata.Hour {
		sp = specByTable[flowdata.TableRollupHour]
	}
	return s.table(sp), `bucket >= ` + at(from) + ` AND bucket < ` + at(to)
}

// Bandwidth returns Network Totals per time bucket (see flowdata.Bandwidth). Short steps
// are answered from raw Flows, with every Flow's bytes spread over the buckets it spans,
// longer ones from the minute or hour Rollups.
func (s *Store) Bandwidth(ctx context.Context, q flowdata.BandwidthQuery) (flowdata.BandwidthResult, error) {
	res, err := flowdata.NewBandwidth(ctx, s, q)
	if err != nil {
		return flowdata.BandwidthResult{}, err
	}
	if res.Source != flowdata.SourceRaw {
		return res, s.bandwidthFromRollups(ctx, &res, q.Exporter)
	}
	step := res.Step.Microseconds()
	from, to := res.From.UnixMicro(), res.To.UnixMicro()
	floor := func(x string) string { return fmt.Sprintf(`(%[1]s - ((%[1]s %% %[2]d) + %[2]d) %% %[2]d)`, x, step) }
	args := []any{}
	exporter := ""
	if q.Exporter.IsValid() {
		exporter = ` AND exporter = ?`
		args = append(args, q.Exporter.String())
	}
	// Flows are filed by end time, so the end bound prunes partitions: a Flow counts if it
	// ended in range or within the day after an hour past the range, as in the DuckDB engine.
	// A Flow becomes one row per bucket it overlaps, with the share of its bytes that
	// falls in that bucket. A Flow with no duration puts all its bytes in its end bucket.
	rows, err := s.read.Query(s.rctx(ctx), fmt.Sprintf(`
SELECT bk, direction, sum(share), sumIf(share, sampled)
FROM (
	SELECT direction, sampled, s, e, bytes, arrayJoin(range(nb)) AS k, b0 + toInt64(k) * %[1]d AS bk,
		if(e <= s, toFloat64(bytes), toFloat64(bytes) * (least(e, bk + %[1]d) - greatest(s, bk)) / (e - s)) AS share
	FROM (
		SELECT direction, bytes, sampling_rate > 1 AS sampled, toUnixTimestamp64Micro(start_ts) AS s, toUnixTimestamp64Micro(end_ts) AS e,
			%[2]s AS b0, %[3]s AS bl, toUInt64(if(bl >= b0, intDiv(bl - b0, %[1]d) + 1, 0)) AS nb
		FROM %[4]s
		WHERE end_ts >= %[5]s AND end_ts < %[8]s AND start_ts < %[6]s AND direction IN (1, 2, 3)%[7]s
	)
)
GROUP BY bk, direction
SETTINGS max_block_size = 4096`, step,
		floor(fmt.Sprintf(`greatest(s, %d)`, from)), floor(fmt.Sprintf(`least(e, %d)`, to-1)),
		s.table(specByTable[flowdata.TableFlows]), at(res.From), at(res.To), exporter, at(dayStart(res.To.Add(time.Hour)).Add(24*time.Hour))), args...)
	if err != nil {
		return flowdata.BandwidthResult{}, fmt.Errorf("bandwidth query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var bucket int64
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
		res.Add(time.UnixMicro(bucket).UTC(), in, out, internal, estimated)
	}
	return res, rows.Err()
}

func (s *Store) bandwidthFromRollups(ctx context.Context, res *flowdata.BandwidthResult, exporter netip.Addr) error {
	g := flowdata.Minute
	if res.Source == flowdata.SourceHour {
		g = flowdata.Hour
	}
	table, where := s.bucketRange(g, res.From, res.To)
	args := []any{}
	if exporter.IsValid() {
		where += ` AND exporter = ?`
		args = append(args, exporter.String())
	}
	rows, err := s.read.Query(s.rctx(ctx), fmt.Sprintf(`
SELECT toUnixTimestamp64Micro(toStartOfInterval(bucket, INTERVAL %d MILLISECOND)) AS b,
	sumIf(bytes_rx, peer_kind = 1), sumIf(bytes_tx, peer_kind = 1), sumIf(bytes_tx, peer_kind = 2),
	sumIf(estimated_rx + estimated_tx, peer_kind = 1) + sumIf(estimated_tx, peer_kind = 2)
FROM %s WHERE %s GROUP BY b`, res.Step.Milliseconds(), table, where), args...)
	if err != nil {
		return fmt.Errorf("bandwidth query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var b int64
		var in, out, internal, estimated float64
		if err := rows.Scan(&b, &in, &out, &internal, &estimated); err != nil {
			return err
		}
		res.Add(time.UnixMicro(b).UTC(), in, out, internal, estimated)
	}
	return rows.Err()
}

// A topDim is the SQL of one dimension of Top over a Rollup: the columns that identify a
// row (host, whether it is the Exporter's host, protocol, Service Port, country, ASN, in
// that order, the order ties are ranked in), the grouping, a filter and the byte sums.
type topDim struct {
	key, group, filter string
	rx, tx, internal   string
}

const (
	netRx       = `sumIf(bytes_rx, peer_kind = 1)`
	netTx       = `sumIf(bytes_tx, peer_kind = 1)`
	netInternal = `sumIf(bytes_tx, peer_kind = 2)`
	ownRx       = `sum(bytes_rx)`
	ownTx       = `sum(bytes_tx)`
	zeroBytes   = `toFloat64(0)`
)

func topDimension(d flowdata.TopDimension) (topDim, bool) {
	switch d {
	case flowdata.TopLocalHosts:
		return topDim{key: `local_host AS host, max(local_is_exporter_host) AS eh, toUInt8(0) AS protocol, toUInt16(0) AS port, '' AS country, toUInt32(0) AS asn`,
			group: `local_host`, rx: ownRx, tx: ownTx, internal: zeroBytes}, true
	case flowdata.TopProtocols:
		return topDim{key: `'' AS host, false AS eh, protocol AS protocol, toUInt16(0) AS port, '' AS country, toUInt32(0) AS asn`,
			group: `protocol`, rx: netRx, tx: netTx, internal: netInternal}, true
	case flowdata.TopServicePorts:
		return topDim{key: `'' AS host, false AS eh, protocol AS protocol, service_port AS port, '' AS country, toUInt32(0) AS asn`,
			group: `protocol, service_port`, rx: netRx, tx: netTx, internal: netInternal}, true
	case flowdata.TopCountries:
		return topDim{key: `'' AS host, false AS eh, toUInt8(0) AS protocol, toUInt16(0) AS port, peer_country AS country, toUInt32(0) AS asn`,
			group: `peer_country`, filter: ` AND peer_kind = 1`, rx: ownRx, tx: ownTx, internal: zeroBytes}, true
	case flowdata.TopASNs:
		return topDim{key: `'' AS host, false AS eh, toUInt8(0) AS protocol, toUInt16(0) AS port, '' AS country, peer_asn AS asn`,
			group: `peer_asn`, filter: ` AND peer_kind = 1`, rx: ownRx, tx: ownTx, internal: zeroBytes}, true
	}
	return topDim{}, false
}

// estimates is the part of a dimension's bytes that was scaled up from sampled Flows,
// summed over the same rows as its bytes.
func (d topDim) estimates() string {
	if d.rx == ownRx {
		return `sum(estimated_rx) + sum(estimated_tx)`
	}
	return `sumIf(estimated_rx + estimated_tx, peer_kind = 1) + sumIf(estimated_tx, peer_kind = 2)`
}

// Top ranks Local Hosts, protocols, Service Ports, countries, ASN Owners or Devices by
// bytes. Equal totals come in the order of the value ranked, so a Limit keeps the same
// ones every time. Ranges of a day or more are answered from hour Rollups, shorter ones
// from minute Rollups while those still hold the range.
func (s *Store) Top(ctx context.Context, q flowdata.TopQuery) (flowdata.TopResult, error) {
	if err := q.Normalize(); err != nil {
		return flowdata.TopResult{}, err
	}
	if q.Dimension == flowdata.TopRemoteIPs {
		r, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: q.From, To: q.To, Exporter: q.Exporter, Limit: q.Limit})
		if err != nil {
			return flowdata.TopResult{}, err
		}
		return r.AsTop(), nil
	}
	g, res, err := q.Rollups(ctx, s)
	if err != nil {
		return flowdata.TopResult{}, err
	}
	if q.Dimension == flowdata.TopDevices {
		return s.topDevices(ctx, q, g, res)
	}
	d, ok := topDimension(q.Dimension)
	if !ok {
		return flowdata.TopResult{}, flowdata.ErrUnknownDimension
	}
	if q.Internet {
		d.filter = ` AND peer_kind = 1`
	}
	table, where := s.bucketRange(g, res.From, res.To)
	where += d.filter
	args := []any{}
	if q.Exporter.IsValid() {
		where += ` AND exporter = ?`
		args = append(args, q.Exporter.String())
	}
	// Host groups are merged below, so every Local Host is read.
	grouping := q.Dimension == flowdata.TopLocalHosts && len(q.HostGroups) > 0
	limit := fmt.Sprintf("LIMIT %d", q.Limit)
	if grouping {
		limit = ""
	}
	rows, err := s.read.Query(s.rctx(ctx), fmt.Sprintf(`
SELECT host, eh, protocol, port, country, asn, rx, tx, internal, est, total,
	sum(total) OVER () AS grand_total, sum(est) OVER () AS grand_est, count() OVER () AS n
FROM (
	SELECT %[1]s, %[2]s AS rx, %[3]s AS tx, %[4]s AS internal, %[5]s AS est, rx + tx + internal AS total
	FROM %[6]s WHERE %[7]s GROUP BY %[8]s
)
ORDER BY total DESC, host, protocol, port, country, asn %[9]s`,
		d.key, d.rx, d.tx, d.internal, d.estimates(), table, where, d.group, limit), args...)
	if err != nil {
		return flowdata.TopResult{}, fmt.Errorf("top %s query: %w", q.Dimension, err)
	}
	defer rows.Close()
	for rows.Next() {
		var it flowdata.TopItem
		var n uint64
		if err := rows.Scan(&it.Host, &it.LocalIsExporterHost, &it.Protocol, &it.ServicePort, &it.Country, &it.ASN,
			&it.ReceivedBytes, &it.SentBytes, &it.InternalBytes, &it.EstimatedBytes, &it.TotalBytes, &res.TotalBytes, &res.EstimatedBytes, &n); err != nil {
			return flowdata.TopResult{}, err
		}
		res.Count = int(n)
		if it.ASN != 0 {
			it.ASNOrg = s.ASNName(it.ASN)
		}
		res.Items = append(res.Items, it)
	}
	if err := rows.Err(); err != nil {
		return flowdata.TopResult{}, err
	}
	if grouping {
		all := flowdata.GroupTopHosts(res.Items, q.HostGroups, len(res.Items))
		res.Count = len(all)
		res.Items = all[:min(q.Limit, len(all))]
	}
	return res, nil
}

// topDevices ranks Local Hosts by Device (TopDevices). A MAC later found to be a router
// hop counts as no MAC. Traffic without a MAC counts toward the Device its address had in
// the range, when it had exactly one (replies that arrived before the address sent
// anything); otherwise by address, merged into host groups as in Top.
func (s *Store) topDevices(ctx context.Context, q flowdata.TopQuery, g flowdata.Granularity, res flowdata.TopResult) (flowdata.TopResult, error) {
	table, where := s.bucketRange(g, res.From, res.To)
	if q.Internet {
		where += ` AND peer_kind = 1`
	}
	args := []any{}
	if q.Exporter.IsValid() {
		where += ` AND exporter = ?`
		args = append(args, q.Exporter.String())
	}
	// Host groups are merged below, so every row is read.
	limit := fmt.Sprintf("LIMIT %d", q.Limit)
	if len(q.HostGroups) > 0 {
		limit = ""
	}
	// h is each address's traffic per MAC, small next to the Rollup, and the one place that
	// reads it; the rest works on h.
	rows, err := s.read.Query(s.rctx(ctx), fmt.Sprintf(`
WITH h AS (
	SELECT local_host, %[1]s AS mac, max(local_is_exporter_host) AS eh, sum(bytes_rx) AS rx, sum(bytes_tx) AS tx,
		sum(estimated_rx + estimated_tx) AS est, max(bucket) AS seen
	FROM %[2]s WHERE %[3]s GROUP BY local_host, mac
),
k AS (
	SELECT local_host, eh, rx, tx, est, seen,
		if(mac != '', mac, if(uniqExactIf(mac, mac != '') OVER (PARTITION BY local_host) = 1, anyIf(mac, mac != '') OVER (PARTITION BY local_host), '')) AS dev
	FROM h
),
g AS (
	SELECT dev, argMax(local_host, (seen, local_host)) AS host, uniqExact(local_host) AS addrs, max(eh) AS eh,
		sum(rx) AS rx, sum(tx) AS tx, sum(est) AS est, max(seen) AS last
	FROM k GROUP BY dev, if(dev = '', local_host, '')
)
SELECT dev, host, addrs, eh, rx, tx, est, last, rx + tx AS total, sum(rx + tx) OVER (), sum(est) OVER (), count() OVER ()
FROM g ORDER BY total DESC, host %[4]s`, deviceExpr(q.Devices, "local_mac"), table, where, limit), args...)
	if err != nil {
		return flowdata.TopResult{}, fmt.Errorf("top devices query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var it flowdata.TopItem
		var addrs, n uint64
		var last time.Time
		if err := rows.Scan(&it.Mac, &it.Host, &addrs, &it.LocalIsExporterHost, &it.ReceivedBytes, &it.SentBytes, &it.EstimatedBytes,
			&last, &it.TotalBytes, &res.TotalBytes, &res.EstimatedBytes, &n); err != nil {
			return flowdata.TopResult{}, err
		}
		res.Count = int(n)
		last = last.UTC()
		it.LastSeen = &last
		it.SetDevice(int(addrs))
		res.Items = append(res.Items, it)
	}
	if err := rows.Err(); err != nil {
		return flowdata.TopResult{}, err
	}
	if len(q.HostGroups) > 0 {
		all := flowdata.GroupTopHosts(res.Items, q.HostGroups, len(res.Items))
		res.Count = len(all)
		res.Items = all[:min(q.Limit, len(all))]
	}
	return res, nil
}

// UsageNow ranks the Devices and domains by their traffic with Remote IPs in [from, to),
// as average bits per second. It reads raw Flows, which carry their domain as soon as
// they are stored, because Domain Rollups run a few minutes behind.
func (s *Store) UsageNow(ctx context.Context, from, to time.Time, groups []netip.Prefix, limit int, devs flowdata.Devices) (flowdata.NowResult, error) {
	res, err := flowdata.NewNow(from, to)
	if err != nil {
		return res, err
	}
	rows, err := s.read.Query(s.rctx(ctx), fmt.Sprintf(`
SELECT coalesce(local_host, '') AS host, %s AS mac, domain, direction, toFloat64(sum(bytes))
FROM %s WHERE end_ts >= %s AND end_ts < %s AND direction IN (1, 2)
GROUP BY host, mac, domain, direction`, deviceExpr(devs, "local_mac"), s.table(specByTable[flowdata.TableFlows]), at(from), at(to)))
	if err != nil {
		return res, fmt.Errorf("usage now: %w", err)
	}
	defer rows.Close()
	var sums []flowdata.NowSum
	for rows.Next() {
		var n flowdata.NowSum
		if err := rows.Scan(&n.Host, &n.MAC, &n.Domain, &n.Dir, &n.Bytes); err != nil {
			return res, err
		}
		sums = append(sums, n)
	}
	if err := rows.Err(); err != nil {
		return res, err
	}
	res.Rank(sums, groups, limit)
	return res, nil
}

// MinuteTraffic returns traffic with the Internet per subject and minute for buckets in
// [from, to), from the minute Rollups. With byPeer each row is one country and ASN of the
// Remote IPs; without, Country and ASN are empty and every subject has one row per
// minute. only restricts it to one subject, "" for all.
func (s *Store) MinuteTraffic(ctx context.Context, kind flowdata.TrafficKind, from, to time.Time, byPeer bool, only string, devs flowdata.Devices) ([]flowdata.TrafficRow, error) {
	var subject, filter string
	switch kind {
	case flowdata.TrafficDevice:
		subject = deviceExpr(devs, "local_mac")
		filter = ` AND subject != ''`
	case flowdata.TrafficHost:
		subject = `local_host`
	case flowdata.TrafficNetwork:
		subject = `'network'`
	default:
		return nil, fmt.Errorf("unknown traffic kind %q", kind)
	}
	peer := `'' AS country, toUInt32(0) AS asn`
	if byPeer {
		peer = `peer_country AS country, peer_asn AS asn`
	}
	args := []any{}
	if only != "" {
		filter += ` AND subject = ?`
		args = append(args, only)
	}
	table, where := s.bucketRange(flowdata.Minute, from, to)
	rows, err := s.read.Query(s.rctx(ctx), fmt.Sprintf(`
SELECT subject, toUnixTimestamp64Micro(bucket) AS b, country, asn, sum(bytes_rx), sum(bytes_tx)
FROM (SELECT %s AS subject, bucket, %s, bytes_rx, bytes_tx FROM %s WHERE %s AND peer_kind = %d)
WHERE 1%s GROUP BY subject, b, country, asn ORDER BY subject, b, country, asn`,
		subject, peer, table, where, rollup.PeerRemote, filter), args...)
	if err != nil {
		return nil, fmt.Errorf("traffic query: %w", err)
	}
	defer rows.Close()
	var out []flowdata.TrafficRow
	for rows.Next() {
		var r flowdata.TrafficRow
		var b int64
		if err := rows.Scan(&r.Subject, &b, &r.Country, &r.ASN, &r.Rx, &r.Tx); err != nil {
			return nil, err
		}
		r.Bucket = time.UnixMicro(b).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}
