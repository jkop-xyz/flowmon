package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The reads behind the Device, Local Host and Remote IP pages. They read Rollups, which
// are summing tables: rows that the server has not merged yet are partial, so every
// query here sums by what it asks for and is exact either way.

// rollupName is the qualified Rollup table of g.
func (s *Store) rollupName(g flowdata.Granularity) string {
	return s.table(specByTable[rollupTable(g)])
}

// rollupRange is the condition that keeps the Rollup rows with a bucket in [from, to).
func rollupRange(from, to time.Time) string {
	return `bucket >= ` + micro(from) + ` AND bucket < ` + micro(to)
}

// DeviceTraffic says which traffic counts as a Device's in the range.
func (s *Store) DeviceTraffic(ctx context.Context, q flowdata.DeviceQuery) (flowdata.DeviceTraffic, error) {
	g, from, to, err := q.Rollups(ctx, s)
	if err != nil {
		return flowdata.DeviceTraffic{}, err
	}
	var a args
	where := rollupRange(from, to) + ` AND local_mac != ''`
	if q.Exporter.IsValid() {
		where += ` AND exporter = ` + a.add(q.Exporter.String())
	}
	rows, err := s.read.Query(s.rctx(ctx), `SELECT local_host, groupUniqArray(local_mac) FROM `+s.rollupName(g)+` WHERE `+where+`
		GROUP BY local_host HAVING countIf(`+a.in("local_mac", q.Owners())+`) > 0`, a...)
	if err != nil {
		return flowdata.DeviceTraffic{}, fmt.Errorf("device traffic: %w", err)
	}
	defer rows.Close()
	var seen []flowdata.AddressMACs
	for rows.Next() {
		var s flowdata.AddressMACs
		if err := rows.Scan(&s.Address, &s.MACs); err != nil {
			return flowdata.DeviceTraffic{}, err
		}
		seen = append(seen, s)
	}
	return q.Traffic(seen), rows.Err()
}

// hostAddresses lists the addresses of q's Local Host that have traffic in [from, to). When
// q.Host is a host group, that is the addresses that count towards it, as in Top.
func (s *Store) hostAddresses(ctx context.Context, g flowdata.Granularity, from, to time.Time, q flowdata.HostQuery) ([]string, error) {
	out := []string{}
	if q.Host.IsSingleIP() {
		return []string{q.Host.Addr().String()}, nil
	}
	all, err := s.readStrings(ctx, nil, `SELECT DISTINCT local_host FROM `+s.rollupName(g)+` WHERE `+rollupRange(from, to))
	if err != nil {
		return nil, err
	}
	isGroup := slices.Contains(q.HostGroups, q.Host)
	for _, h := range all {
		a, err := netip.ParseAddr(h)
		if err != nil || !q.Host.Contains(a) {
			continue
		}
		if isGroup {
			if g, _ := flowdata.LongestGroup(a, q.HostGroups); g != q.Host {
				continue
			}
		}
		out = append(out, h)
	}
	slices.Sort(out)
	return out, nil
}

// readStrings appends the one string column of a query to out, sorted.
func (s *Store) readStrings(ctx context.Context, out []string, query string, a ...any) ([]string, error) {
	rows, err := s.read.Query(s.rctx(ctx), query, a...)
	if err != nil {
		return nil, fmt.Errorf("local host addresses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	slices.Sort(out)
	return out, rows.Err()
}

// HostAddresses returns the addresses of a Local Host or Device that had traffic in the range, for
// filtering other queries (such as Top Remote IPs) to it.
func (s *Store) HostAddresses(ctx context.Context, q flowdata.HostQuery) ([]string, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	if q.Device != nil {
		return q.Device.Addresses, nil
	}
	if q.Host.IsSingleIP() {
		return []string{q.Host.Addr().String()}, nil
	}
	g, from, to, err := q.Rollups(ctx, s)
	if err != nil {
		return nil, err
	}
	return s.hostAddresses(ctx, g, from, to, q)
}

// hostWhere is the condition that keeps a Local Host's or Device's Rollup rows of g in
// [from, to), and of the Exporter if q has one. It is "" when there is nothing to read.
func (s *Store) hostWhere(ctx context.Context, a *args, g flowdata.Granularity, from, to time.Time, q flowdata.HostQuery) (string, error) {
	w := rollupRange(from, to) + ` AND `
	if q.Device != nil {
		w += deviceWhere(a, q.Device, "local_mac", "local_host")
	} else {
		addrs, err := s.hostAddresses(ctx, g, from, to, q)
		if err != nil || len(addrs) == 0 {
			return "", err
		}
		w += `local_host IN ` + a.add(addrs)
	}
	if q.Exporter.IsValid() {
		w += ` AND exporter = ` + a.add(q.Exporter.String())
	}
	return w, nil
}

// HostTraffic returns what a Local Host received and sent per time bucket, from every
// Peer. It is answered from Rollups, so the finest step is a minute.
func (s *Store) HostTraffic(ctx context.Context, q flowdata.HostQuery) (flowdata.HostTrafficResult, error) {
	g, res, err := flowdata.NewHostTraffic(ctx, s, q)
	if err != nil {
		return flowdata.HostTrafficResult{}, err
	}
	var a args
	where, err := s.hostWhere(ctx, &a, g, res.From, res.To, q)
	if err != nil || where == "" {
		return res, err
	}
	rows, err := s.read.Query(s.rctx(ctx), fmt.Sprintf(`SELECT toUnixTimestamp(toStartOfInterval(bucket, toIntervalSecond(%d))) AS b,
	sum(bytes_rx), sum(bytes_tx), sum(estimated_rx + estimated_tx)
FROM %s WHERE %s GROUP BY b`, int64(res.Step.Seconds()), s.rollupName(g), where), a...)
	if err != nil {
		return flowdata.HostTrafficResult{}, fmt.Errorf("local host traffic query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var b uint32
		var rx, tx, est float64
		if err := rows.Scan(&b, &rx, &tx, &est); err != nil {
			return flowdata.HostTrafficResult{}, err
		}
		res.Add(time.Unix(int64(b), 0), rx, tx, est)
	}
	return res, rows.Err()
}

// HostDetail summarises a Local Host's traffic over a range.
func (s *Store) HostDetail(ctx context.Context, q flowdata.HostQuery) (flowdata.HostSummary, error) {
	g, from, to, err := q.Rollups(ctx, s)
	if err != nil {
		return flowdata.HostSummary{}, err
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	res := flowdata.HostSummary{From: from, To: to, Source: flowdata.Source(g), Addresses: []flowdata.HostAddress{},
		Ports: []flowdata.HostItem{}, LocalPeers: []flowdata.HostItem{}, Countries: []flowdata.HostItem{}, ASNs: []flowdata.HostItem{}}
	var a args
	where, err := s.hostWhere(ctx, &a, g, from, to, q)
	if err != nil || where == "" {
		return res, err
	}

	// One scan, grouped several ways: k says which grouping a row belongs to, and the
	// columns a grouping leaves out hold their default.
	query := fmt.Sprintf(`SELECT multiIf(grouping(local_host) = 0, 'address', grouping(service_port) = 0, 'port', grouping(peer_local_host) = 0, 'peer',
		grouping(peer_country) = 0, 'country', grouping(peer_asn) = 0, 'asn', grouping(peer_kind) = 0, 'kind', 'total') AS k,
	local_host, protocol, service_port, peer_local_host, peer_country, peer_asn, peer_kind,
	sum(bytes_rx), sum(bytes_tx), toFloat64(sum(flows)), max(local_is_exporter_host), sum(estimated_rx + estimated_tx)
FROM %s WHERE %s
GROUP BY GROUPING SETS ((local_host), (protocol, service_port), (peer_kind, peer_local_host), (peer_kind, peer_country), (peer_kind, peer_asn), (peer_kind), ())`,
		s.rollupName(g), where)
	rows, err := s.read.Query(s.rctx(ctx), query, a...)
	if err != nil {
		return flowdata.HostSummary{}, fmt.Errorf("local host query: %w", err)
	}
	defer rows.Close()
	var peers []flowdata.TopItem
	for rows.Next() {
		var k, host, peer, country string
		var proto, kind uint8
		var port uint16
		var asn uint32
		var rx, tx, flows, est float64
		var leh bool
		if err := rows.Scan(&k, &host, &proto, &port, &peer, &country, &asn, &kind, &rx, &tx, &flows, &leh, &est); err != nil {
			return flowdata.HostSummary{}, err
		}
		it := flowdata.HostItem{ReceivedBytes: rx, SentBytes: tx, TotalBytes: rx + tx, Flows: flows, EstimatedBytes: est}
		switch {
		case k == "address":
			res.Addresses = append(res.Addresses, flowdata.HostAddress{Address: host, ReceivedBytes: rx, SentBytes: tx, TotalBytes: rx + tx})
		case k == "port":
			it.Protocol, it.ServicePort = proto, port
			res.Ports = append(res.Ports, it)
		case k == "peer" && kind == 2:
			peers = append(peers, flowdata.TopItem{Host: peer, ReceivedBytes: rx, SentBytes: tx, TotalBytes: rx + tx, Flows: flows, EstimatedBytes: est})
		case k == "country" && kind == 1:
			it.Country = country
			res.Countries = append(res.Countries, it)
		case k == "asn" && kind == 1:
			it.ASN = asn
			res.ASNs = append(res.ASNs, it)
		case k == "kind" && kind == 1:
			res.RemoteBytes = rx + tx
		case k == "kind" && kind == 2:
			res.InternalBytes = rx + tx
		case k == "total":
			res.ReceivedBytes, res.SentBytes, res.Flows, res.LocalIsExporterHost, res.EstimatedBytes = rx, tx, flows, leh, est
		}
	}
	if err := rows.Err(); err != nil {
		return flowdata.HostSummary{}, err
	}
	for _, p := range flowdata.GroupTopHosts(peers, q.HostGroups, q.Limit) {
		res.LocalPeers = append(res.LocalPeers, flowdata.HostItem{Host: p.Host, Addresses: p.Addresses,
			ReceivedBytes: p.ReceivedBytes, SentBytes: p.SentBytes, TotalBytes: p.TotalBytes, Flows: p.Flows, EstimatedBytes: p.EstimatedBytes})
	}
	// Ranked by traffic; ties go to the smaller address, port or name, so a page doesn't reshuffle.
	byTotal := func(a, b float64, tie int) int {
		switch {
		case a > b:
			return -1
		case a < b:
			return 1
		}
		return tie
	}
	slices.SortFunc(res.Addresses, func(x, y flowdata.HostAddress) int {
		return byTotal(x.TotalBytes, y.TotalBytes, strings.Compare(x.Address, y.Address))
	})
	slices.SortFunc(res.Ports, func(x, y flowdata.HostItem) int {
		return byTotal(x.TotalBytes, y.TotalBytes, int(x.Protocol)<<16+int(x.ServicePort)-int(y.Protocol)<<16-int(y.ServicePort))
	})
	slices.SortFunc(res.Countries, func(x, y flowdata.HostItem) int {
		return byTotal(x.TotalBytes, y.TotalBytes, strings.Compare(x.Country, y.Country))
	})
	slices.SortFunc(res.ASNs, func(x, y flowdata.HostItem) int {
		return byTotal(x.TotalBytes, y.TotalBytes, int(x.ASN)-int(y.ASN))
	})
	for _, l := range []*[]flowdata.HostItem{&res.Ports, &res.Countries, &res.ASNs} {
		*l = (*l)[:min(q.Limit, len(*l))]
	}
	for i := range res.ASNs {
		if res.ASNs[i].ASN != 0 {
			res.ASNs[i].ASNOrg = s.ASNName(res.ASNs[i].ASN)
		}
	}
	return res, nil
}

// BusyMACs returns the MACs that Flows had in [from, to), from the hour Rollups of the
// hours it covers. Merges are not applied: that is the caller's state.
func (s *Store) BusyMACs(ctx context.Context, from, to time.Time) ([]string, error) {
	rows, err := s.read.Query(s.rctx(ctx), `SELECT DISTINCT local_mac FROM `+s.rollupName(flowdata.Hour)+` WHERE `+
		rollupRange(from.UTC().Truncate(time.Hour), to.UTC())+` AND local_mac != ''`)
	if err != nil {
		return nil, fmt.Errorf("busy MACs: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
