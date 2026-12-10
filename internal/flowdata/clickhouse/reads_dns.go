package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The DNS reads: the DNS Query log (LatestDNS, RemoteNames, DNSSummary) and the checks on
// raw Flows that tell which DNS servers Devices send to (DNSServers, DNSUses).

// dnsTopLimit is how many names, clients and answers a summary lists.
const dnsTopLimit = 15

// dnsStep picks a chart step of whole minutes, about 120 points over the range.
func dnsStep(r time.Duration) time.Duration {
	step := (r / 120).Truncate(time.Minute)
	if step < time.Minute {
		step = time.Minute
	}
	return step
}

// queryDNS lists the DNS Queries that match where (a condition on the dns table's
// columns, with args bound to its placeholders), oldest first.
func (s *Store) queryDNS(ctx context.Context, where string, limit int, args ...any) ([]flowdata.DNSQuery, error) {
	sp := specByTable[flowdata.TableDNS]
	q := `SELECT ` + sp.colNames() + ` FROM ` + s.table(sp) + ` WHERE ` + where + ` ORDER BY time, source, client, name`
	if limit > 0 {
		q += fmt.Sprintf(` LIMIT %d`, limit)
	}
	rows, err := s.read.Query(s.rctx(ctx), q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flowdata.DNSQuery
	for rows.Next() {
		hs := make([]any, len(sp.cols))
		for i, c := range sp.cols {
			hs[i] = holder(c.kind)
		}
		if err := rows.Scan(hs...); err != nil {
			return nil, err
		}
		r := make(flowdata.Row, len(hs))
		for i, c := range sp.cols {
			r[i] = value(c.kind, hs[i])
		}
		out = append(out, dnsQueryOf(r))
	}
	return out, rows.Err()
}

// DNSQueries lists the queries in [from, to), oldest first, at most limit.
func (s *Store) DNSQueries(ctx context.Context, from, to time.Time, limit int) ([]flowdata.DNSQuery, error) {
	if limit <= 0 {
		return nil, nil
	}
	return s.queryDNS(ctx, `time >= `+micro(from)+` AND time < `+micro(to), limit)
}

// dnsQueryOf is the DNS Query a row of TableDNS holds.
func dnsQueryOf(r flowdata.Row) flowdata.DNSQuery {
	q := flowdata.DNSQuery{Time: r[0].(time.Time), Source: r[1].(string), ClientName: r[3].(string), Name: r[4].(string), Registrable: r[5].(string),
		Type: r[6].(string), Status: r[7].(string), Blocked: r[10].(bool), Reason: r[11].(string), Rule: r[12].(string), Upstream: r[13].(string),
		Elapsed: time.Duration(r[14].(float64) * float64(time.Millisecond)), Cached: r[15].(bool), Protocol: r[16].(string)}
	q.Client, _ = netip.ParseAddr(r[2].(string))
	for _, a := range r[8].([]string) {
		if addr, err := netip.ParseAddr(a); err == nil {
			q.Answers = append(q.Answers, addr)
		}
	}
	if c := r[9].([]string); len(c) > 0 {
		q.CNAMEs = c
	}
	return q
}

// LatestDNS returns when source's newest stored DNS Query happened, and source's queries
// from within before it up to it, so a poller can resume without storing one twice. It
// returns the zero time when source has none.
func (s *Store) LatestDNS(ctx context.Context, source string, within time.Duration) (time.Time, []flowdata.DNSQuery, error) {
	var n uint64
	var latest time.Time
	// The table is ordered by (source, time), so this reads the end of one source's run.
	if err := s.read.QueryRow(s.rctx(ctx), `SELECT count(), max(time) FROM `+s.qual("dns")+` WHERE source = ?`, source).Scan(&n, &latest); err != nil {
		return time.Time{}, nil, err
	}
	if n == 0 {
		return time.Time{}, nil, nil
	}
	latest = latest.UTC()
	qs, err := s.queryDNS(ctx, `source = ? AND time >= `+micro(latest.Add(-within))+` AND time <= `+micro(latest), 0, source)
	return latest, qs, err
}

// RemoteNames returns the names ip was an answer to in [from, to), most looked up first,
// at most limit.
func (s *Store) RemoteNames(ctx context.Context, ip netip.Addr, from, to time.Time, limit int) ([]flowdata.RemoteName, error) {
	out := []flowdata.RemoteName{}
	rows, err := s.read.Query(s.rctx(ctx), `SELECT name, count(), uniqExact(client), max(time) FROM `+s.qual("dns")+`
		WHERE time >= `+micro(from)+` AND time < `+micro(to)+` AND has(answers, ?)
		GROUP BY name ORDER BY count() DESC, name LIMIT ?`, ip.Unmap().String(), uint64(max(limit, 0)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n flowdata.RemoteName
		var lookups, clients uint64
		if err := rows.Scan(&n.Name, &lookups, &clients, &n.Last); err != nil {
			return nil, err
		}
		n.Lookups, n.Clients, n.Last = int(lookups), int(clients), n.Last.UTC()
		out = append(out, n)
	}
	return out, rows.Err()
}

// DNSSummary counts the DNS Queries in f's range.
func (s *Store) DNSSummary(ctx context.Context, f flowdata.DNSFilter) (flowdata.DNSSummary, error) {
	if !f.To.After(f.From) || f.To.Sub(f.From) > flowdata.MaxRange {
		return flowdata.DNSSummary{}, flowdata.ErrInvalidRange
	}
	step := dnsStep(f.To.Sub(f.From))
	from, to := f.From.UTC().Truncate(step), f.To.UTC()
	res := flowdata.DNSSummary{From: from, To: to, StepSeconds: int(step.Seconds()), Points: []flowdata.DNSPoint{}, TopNames: []flowdata.DNSName{},
		TopBlocked: []flowdata.DNSName{}, TopClients: []flowdata.DNSClient{}, Upstreams: []flowdata.DNSUpstream{}}
	days, _ := s.Days(ctx, flowdata.TableDNS)
	if len(days) > 0 {
		res.Since = &days[0]
	}
	// With no day of queries in the range there are no points, as in the DuckDB engine.
	if !slices.ContainsFunc(days, func(d time.Time) bool { return d.Before(to) && d.Add(24*time.Hour).After(from) }) {
		return res, nil
	}
	where := `time >= ` + micro(from) + ` AND time < ` + micro(to)
	var args []any
	if f.Clients != nil {
		if len(f.Clients) == 0 {
			where += ` AND 0`
		} else {
			where += ` AND client IN (?)`
			args = append(args, f.Clients)
		}
	}
	if f.Domain != "" {
		where += ` AND (name = ? OR endsWith(name, concat('.', ?)))`
		args = append(args, f.Domain, f.Domain)
	}
	base := `FROM ` + s.qual("dns") + ` WHERE ` + where
	query := func(sel string, scan func(scan func(...any) error) error) error {
		rows, err := s.read.Query(s.rctx(ctx), sel, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows.Scan); err != nil {
				return err
			}
		}
		return rows.Err()
	}

	if err := query(`SELECT count(), countIf(blocked), uniqExact(client) `+base, func(scan func(...any) error) error {
		var n, blocked, clients uint64
		if err := scan(&n, &blocked, &clients); err != nil {
			return err
		}
		res.Queries, res.Blocked, res.Clients = int(n), int(blocked), int(clients)
		return nil
	}); err != nil {
		return res, err
	}
	perMinute := step.Minutes()
	// Each lookup's point is counted from from itself, in whole microseconds, so that the
	// points can't fall out of step with it.
	counts := map[int64][2]uint64{}
	if err := query(fmt.Sprintf(`SELECT intDiv(toUnixTimestamp64Micro(time) - %d, %d) AS i, count(), countIf(blocked) `, from.UnixMicro(), step.Microseconds())+base+` GROUP BY i`,
		func(scan func(...any) error) error {
			var i int64
			var n, blocked uint64
			if err := scan(&i, &n, &blocked); err != nil {
				return err
			}
			counts[i] = [2]uint64{n, blocked}
			return nil
		}); err != nil {
		return res, err
	}
	for i, t := int64(0), from; t.Before(to); i, t = i+1, t.Add(step) {
		c := counts[i]
		res.Points = append(res.Points, flowdata.DNSPoint{T: t, Queries: float64(c[0]) / perMinute, Blocked: float64(c[1]) / perMinute})
	}

	nameCol := `registrable`
	if f.Domain != "" {
		nameCol = `name`
	}
	scanName := func(into *[]flowdata.DNSName) func(func(...any) error) error {
		return func(scan func(...any) error) error {
			var n flowdata.DNSName
			var queries, blocked, clients uint64
			if err := scan(&n.Name, &queries, &blocked, &clients, &n.Last); err != nil {
				return err
			}
			n.Queries, n.Blocked, n.Clients, n.Last = int(queries), int(blocked), int(clients), n.Last.UTC()
			*into = append(*into, n)
			return nil
		}
	}
	names := `SELECT ` + nameCol + `, count(), countIf(blocked), uniqExact(client), max(time) ` + base
	if err := query(names+` GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT `+fmt.Sprint(dnsTopLimit), scanName(&res.TopNames)); err != nil {
		return res, err
	}
	if err := query(names+` AND blocked GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT `+fmt.Sprint(dnsTopLimit), scanName(&res.TopBlocked)); err != nil {
		return res, err
	}
	if err := query(`SELECT client, max(client_name), count(), countIf(blocked), max(time) `+base+`
		GROUP BY client ORDER BY 3 DESC, 1 LIMIT `+fmt.Sprint(dnsTopLimit), func(scan func(...any) error) error {
		var c flowdata.DNSClient
		var queries, blocked uint64
		if err := scan(&c.Client, &c.ClientName, &queries, &blocked, &c.Last); err != nil {
			return err
		}
		c.Queries, c.Blocked, c.Last = int(queries), int(blocked), c.Last.UTC()
		res.TopClients = append(res.TopClients, c)
		return nil
	}); err != nil {
		return res, err
	}
	if err := query(`SELECT upstream, count(), avg(elapsed_ms), quantileExactInclusive(0.95)(elapsed_ms) `+base+`
		AND NOT cached AND NOT blocked AND upstream != '' GROUP BY upstream ORDER BY 2 DESC, 1 LIMIT 10`, func(scan func(...any) error) error {
		var u flowdata.DNSUpstream
		var queries uint64
		if err := scan(&u.Upstream, &queries, &u.AvgMs, &u.P95Ms); err != nil {
			return err
		}
		u.Queries = int(queries)
		res.Upstreams = append(res.Upstreams, u)
		return nil
	}); err != nil {
		return res, err
	}
	if f.Domain != "" {
		res.Answers = []flowdata.DNSAnswer{}
		if err := query(`SELECT arrayJoin(answers) AS a, count(), max(time) `+base+` AND NOT blocked
			GROUP BY a ORDER BY 2 DESC, 1 LIMIT `+fmt.Sprint(dnsTopLimit), func(scan func(...any) error) error {
			var an flowdata.DNSAnswer
			var queries uint64
			if err := scan(&an.Address, &queries, &an.Last); err != nil {
				return err
			}
			an.Queries, an.Last = int(queries), an.Last.UTC()
			res.Answers = append(res.Answers, an)
			return nil
		}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// dnsFlows is the condition that picks the raw Flows that are DNS to a server: sent by a
// Local Host to port 53, or 853 for DNS over TLS, to a Remote IP or another Local Host.
func dnsFlows(from, to time.Time) string {
	return fmt.Sprintf(`end_ts >= %s AND start_ts < %s AND direction IN (%d, %d) AND peer_port IN (53, 853) AND peer IS NOT NULL`,
		micro(from), micro(to), flow.DirectionOutbound, flow.DirectionInternal)
}

// DNSServers lists the DNS servers addrs sent to in [from, to), busiest first. Raw Flows
// only: older ranges have none.
func (s *Store) DNSServers(ctx context.Context, addrs []string, from, to time.Time) ([]flowdata.DNSServer, error) {
	out := []flowdata.DNSServer{}
	if len(addrs) == 0 {
		return out, nil
	}
	rows, err := s.read.Query(s.rctx(ctx), `SELECT peer, peer_port, count(), sum(bytes), max(end_ts) FROM `+s.qual("flows")+`
		WHERE `+dnsFlows(from, to)+` AND local_host IN (?)
		GROUP BY peer, peer_port ORDER BY count() DESC, peer, peer_port LIMIT 20`, addrs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d flowdata.DNSServer
		var peer *string
		var flows uint64
		if err := rows.Scan(&peer, &d.Port, &flows, &d.Bytes, &d.Last); err != nil {
			return nil, err
		}
		d.Server, d.Flows, d.Last = *peer, int(flows), d.Last.UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}

// DNSUses lists which Devices sent DNS (port 53, or 853 for DNS over TLS) to which servers
// in [from, to). Raw Flows only. Flows with no Device are left out.
func (s *Store) DNSUses(ctx context.Context, from, to time.Time, devs flowdata.Devices) ([]flowdata.DNSUse, error) {
	rows, err := s.read.Query(s.rctx(ctx), `SELECT `+mergedMAC(devs, "local_mac")+` AS mac, peer, peer_port, count(), max(end_ts) FROM `+s.qual("flows")+`
		WHERE `+dnsFlows(from, to)+` AND local_mac != ''
		GROUP BY mac, peer, peer_port ORDER BY mac, peer, peer_port`)
	if err != nil {
		return nil, fmt.Errorf("dns uses: %w", err)
	}
	defer rows.Close()
	var out []flowdata.DNSUse
	for rows.Next() {
		var u flowdata.DNSUse
		var mac string
		var server *string
		var flows uint64
		if err := rows.Scan(&mac, &server, &u.Port, &flows, &u.Last); err != nil {
			return nil, err
		}
		var err error
		if u.MAC, err = flow.ParseMAC(mac); err != nil {
			continue
		}
		if u.Server, err = netip.ParseAddr(*server); err != nil {
			continue
		}
		u.Flows, u.Server, u.Last = int(flows), u.Server.Unmap(), u.Last.UTC()
		out = append(out, u)
	}
	return out, rows.Err()
}

// mergedMAC is the MAC col counts as: its merge target, or itself. MACs come from
// flow.MAC, so they hold only hex digits and colons and are safe as literals.
func mergedMAC(d flowdata.Devices, col string) string {
	if len(d.Merged) == 0 {
		return col
	}
	macs := make([]flow.MAC, 0, len(d.Merged))
	for m := range d.Merged {
		macs = append(macs, m)
	}
	sort.Slice(macs, func(i, j int) bool { return macs[i].String() < macs[j].String() })
	from, to := make([]string, len(macs)), make([]string, len(macs))
	for i, m := range macs {
		from[i], to[i] = `'`+m.String()+`'`, `'`+d.Merged[m].String()+`'`
	}
	return `transform(` + col + `, [` + strings.Join(from, ", ") + `], [` + strings.Join(to, ", ") + `], ` + col + `)`
}
