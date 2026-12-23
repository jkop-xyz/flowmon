package duckdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

var sortColumns = map[flowdata.FlowSort]string{
	flowdata.SortEnd: "end_ts", flowdata.SortStart: "start_ts", flowdata.SortBytes: "bytes", flowdata.SortPackets: "packets",
	flowdata.SortDuration: "date_diff('millisecond', start_ts, end_ts)",
}

// listColumns are the columns scanFlowItem reads.
const listColumns = `exporter, observation_domain, received, start_ts, end_ts, direction, src, dst, src_port, dst_port,
	local_host, local_is_exporter_host, local_port, peer, peer_port, protocol, bytes, packets,
	coalesce(peer_country, ''), coalesce(peer_asn, 0), coalesce(sampling_rate, 0), coalesce(domain, '')`

func (s *Store) scanFlowItem(rows interface{ Scan(...any) error }) (flowdata.FlowItem, error) {
	var f flowdata.FlowItem
	var k struct {
		domain   uint32
		received time.Time
	}
	var dir uint8
	var local, peer sql.NullString
	if err := rows.Scan(&f.Exporter, &k.domain, &k.received, &f.Start, &f.End, &dir, &f.Src, &f.Dst, &f.SrcPort, &f.DstPort,
		&local, &f.LocalIsExporterHost, &f.LocalPort, &peer, &f.PeerPort, &f.Protocol, &f.Bytes, &f.Packets,
		&f.Country, &f.ASN, &f.SamplingRate, &f.Domain); err != nil {
		return f, err
	}
	f.LocalHost, f.Peer = local.String, peer.String
	if f.ASN != 0 {
		f.ASNOrg = s.ASNName(f.ASN)
	}
	f.Finish(dir, k.domain, k.received)
	return f, nil
}

// inIPv4Net is a condition that holds when col, an address as text, is an IPv4 address in
// p. An IPv6 address, or anything else that isn't four numbers, doesn't hold it.
func inIPv4Net(a *sqlArgs, col string, p netip.Prefix) string {
	// A network on a whole-octet boundary is a text prefix: "198.51.100." for a /24. No IPv6
	// address starts with digits and a dot, so it doesn't match.
	if b := p.Bits(); b == 8 || b == 16 || b == 24 {
		octets := strings.Split(p.Masked().Addr().String(), ".")
		return fmt.Sprintf(`starts_with(%s, %s)`, col, a.add(strings.Join(octets[:b/8], ".")+"."))
	}
	lo := uint64(0)
	for _, b := range p.Masked().Addr().As4() {
		lo = lo<<8 | uint64(b)
	}
	hi := lo | (1<<(32-p.Bits()) - 1)
	part := func(i int) string { return fmt.Sprintf("TRY_CAST(split_part(%s, '.', %d) AS BIGINT)", col, i) }
	return fmt.Sprintf(`(%s * 16777216 + %s * 65536 + %s * 256 + %s) BETWEEN %s AND %s`, part(1), part(2), part(3), part(4), a.add(lo), a.add(hi))
}

// where returns the query's filters as SQL.
func flowWhere(q flowdata.FlowQuery, a *sqlArgs) string {
	w := fmt.Sprintf(`end_ts >= %s AND start_ts < %s`, a.add(q.From.UTC()), a.add(q.To.UTC()))
	if q.Exporter.IsValid() {
		w += ` AND exporter = ` + a.add(q.Exporter.String())
	}
	if q.LocalHosts != nil {
		w += fmt.Sprintf(` AND (%s OR (direction = 3 AND %s))`, inList(a, "local_host", q.LocalHosts), inList(a, "peer", q.LocalHosts))
	}
	// With a Local Host or Device in the query, a Remote filter also keeps Internal Flows
	// between it and that address: the pair a Local Peer is.
	pair := q.LocalHosts != nil || q.Device != nil
	if q.Remote.IsValid() {
		ip := a.add(q.Remote.Unmap().String())
		if pair {
			w += fmt.Sprintf(` AND ((direction IN (1, 2) AND peer = %[1]s) OR (direction = 3 AND (peer = %[1]s OR local_host = %[1]s)))`, ip)
		} else {
			w += ` AND direction IN (1, 2) AND peer = ` + ip
		}
	}
	if q.RemoteNet.IsValid() {
		if pair {
			w += fmt.Sprintf(` AND ((direction IN (1, 2) AND %s) OR (direction = 3 AND (%s OR %s)))`,
				inIPv4Net(a, "peer", q.RemoteNet), inIPv4Net(a, "peer", q.RemoteNet), inIPv4Net(a, "local_host", q.RemoteNet))
		} else {
			w += ` AND direction IN (1, 2) AND ` + inIPv4Net(a, "peer", q.RemoteNet)
		}
	}
	if q.HasASN {
		w += ` AND direction IN (1, 2) AND peer_asn = ` + a.add(q.ASN)
	}
	if q.Country != "" {
		w += ` AND peer_country = ` + a.add(q.Country)
	}
	if q.HasProtocol {
		w += ` AND protocol = ` + a.add(q.Protocol)
	}
	if q.Domain != "" {
		w += fmt.Sprintf(` AND (domain = %[1]s OR ends_with(domain, '.' || %[1]s))`, a.add(q.Domain))
	}
	if q.Device != nil {
		w += fmt.Sprintf(` AND (%s OR (direction = 3 AND %s))`, deviceWhere(a, q.Device, "local_mac", "local_host"), deviceWhere(a, q.Device, "peer_mac", "peer"))
	}
	if q.NoDomain {
		w += ` AND direction IN (1, 2) AND coalesce(domain, '') = ''`
	}
	if q.Port != 0 {
		p := a.add(q.Port)
		w += fmt.Sprintf(` AND (src_port = %[1]s OR dst_port = %[1]s OR post_nat_src_port = %[1]s OR post_nat_dst_port = %[1]s)`, p)
	}
	if len(q.Directions) > 0 {
		ds := make([]string, len(q.Directions))
		for i, d := range q.Directions {
			ds[i] = strconv.Itoa(int(d))
		}
		w += ` AND direction IN (` + strings.Join(ds, ", ") + `)`
	}
	return w
}

// Flows lists the raw Flows that match q, one page at a time.
func (s *Store) Flows(ctx context.Context, q flowdata.FlowQuery) (flowdata.FlowPage, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.FlowPage{}, flowdata.ErrInvalidRange
	}
	if q.Sort == "" {
		q.Sort = flowdata.SortEnd
	}
	order, ok := sortColumns[q.Sort]
	if !ok {
		return flowdata.FlowPage{}, flowdata.ErrUnknownSort
	}
	if q.Limit <= 0 || q.Limit > flowdata.MaxFlowList {
		q.Limit = 100
	}
	q.Offset = min(max(q.Offset, 0), flowdata.MaxFlowOffset)
	page := flowdata.FlowPage{Items: []flowdata.FlowItem{}}
	if days := s.rawDays(time.Time{}); len(days) > 0 {
		page.RawFrom = &days[0]
	}
	// Flows are filed by end time.
	tables := s.tablesFor(q.From, q.To.Add(rollup.MaxSpread))
	if len(tables) == 0 {
		return page, nil
	}
	a := &sqlArgs{}
	where := flowWhere(q, a)
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT * FROM %s WHERE %s`, t, where)
	}
	union := strings.Join(parts, "\nUNION ALL\n")

	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM (`+union+`)`, a.args...).Scan(&page.Total); err != nil {
		return flowdata.FlowPage{}, fmt.Errorf("flows count: %w", err)
	}
	dir := "DESC"
	if q.Asc {
		dir = "ASC"
	}
	// Ties are broken by every key column, so pages don't overlap.
	query := fmt.Sprintf(`SELECT %s FROM (%s) ORDER BY %s %s, end_ts %[4]s, start_ts %[4]s, exporter, src, dst, src_port, dst_port, protocol, bytes, observation_domain, received
LIMIT %d OFFSET %d`, listColumns, union, order, dir, q.Limit, q.Offset)
	rows, err := s.db.QueryContext(ctx, query, a.args...)
	if err != nil {
		return flowdata.FlowPage{}, fmt.Errorf("flows query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		f, err := s.scanFlowItem(rows)
		if err != nil {
			return flowdata.FlowPage{}, err
		}
		page.Items = append(page.Items, f)
	}
	return page, rows.Err()
}

// groupArms are, for each grouping, the SELECTs over the matching Flows f whose rows are
// summed: each row's key, whether the key is an Internal Peer, and its Service.
var groupArms = map[flowdata.FlowGroupBy][]string{
	flowdata.GroupLocalHost: {
		`SELECT coalesce(local_host, '') AS key, false AS internal, 0 AS protocol, 0 AS port, bytes, packets FROM f`,
		`SELECT peer, false, 0, 0, bytes, packets FROM f WHERE direction = 3`,
	},
	flowdata.GroupPeer: {
		`SELECT coalesce(peer, '') AS key, direction = 3 AS internal, 0 AS protocol, 0 AS port, bytes, packets FROM f`,
		`SELECT local_host, true, 0, 0, bytes, packets FROM f WHERE direction = 3`,
	},
	flowdata.GroupService: {fmt.Sprintf(`SELECT '' AS key, false AS internal, protocol,
	CASE WHEN local_host IS NULL THEN %s ELSE %s END AS port, bytes, packets FROM f`, servicePortOf("src_port", "dst_port"), servicePortSQL)},
	flowdata.GroupExporter: {`SELECT exporter AS key, false AS internal, 0 AS protocol, 0 AS port, bytes, packets FROM f`},
}

// FlowGroups sums the Flows q matches by, the groups with the most bytes first.
func (s *Store) FlowGroups(ctx context.Context, q flowdata.FlowQuery, by flowdata.FlowGroupBy) (flowdata.FlowGroupPage, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.FlowGroupPage{}, flowdata.ErrInvalidRange
	}
	arms, ok := groupArms[by]
	if !ok {
		return flowdata.FlowGroupPage{}, flowdata.ErrUnknownGroup
	}
	if q.Limit <= 0 || q.Limit > flowdata.MaxFlowGroups {
		q.Limit = 100
	}
	page := flowdata.FlowGroupPage{Groups: []flowdata.FlowGroup{}}
	if days := s.rawDays(time.Time{}); len(days) > 0 {
		page.RawFrom = &days[0]
	}
	tables := s.tablesFor(q.From, q.To.Add(rollup.MaxSpread))
	if len(tables) == 0 {
		return page, nil
	}
	a := &sqlArgs{}
	where := flowWhere(q, a)
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT * FROM %s WHERE %s`, t, where)
	}
	query := fmt.Sprintf(`WITH f AS (%s)
SELECT key, bool_or(internal), protocol, port, count(*), sum(bytes)::UBIGINT, sum(packets)::UBIGINT, count(*) OVER ()
FROM (%s) GROUP BY key, protocol, port ORDER BY 6 DESC, key, protocol, port LIMIT %d`,
		strings.Join(parts, "\nUNION ALL\n"), strings.Join(arms, "\nUNION ALL\n"), q.Limit)
	rows, err := s.db.QueryContext(ctx, query, a.args...)
	if err != nil {
		return flowdata.FlowGroupPage{}, fmt.Errorf("flow groups: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var g flowdata.FlowGroup
		if err := rows.Scan(&g.Key, &g.Internal, &g.Protocol, &g.ServicePort, &g.Flows, &g.Bytes, &g.Packets, &page.Total); err != nil {
			return flowdata.FlowGroupPage{}, err
		}
		page.Groups = append(page.Groups, g)
	}
	return page, rows.Err()
}

// Flow returns one raw Flow by the ID a list gave it, or ErrNotFound when it is gone
// (retention dropped its day, or reprocessing changed it).
func (s *Store) Flow(ctx context.Context, id string) (flowdata.FlowDetail, error) {
	k, err := flowdata.ParseFlowKey(id)
	if err != nil {
		return flowdata.FlowDetail{}, err
	}
	table := dayTable(k.End)
	s.mu.Lock()
	exists := s.days[table]
	s.mu.Unlock()
	if !exists {
		return flowdata.FlowDetail{}, flowdata.ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+listColumns+`, export_time, time_estimated, post_nat_src, post_nat_dst,
	post_nat_src_port, post_nat_dst_port, ingress_interface, egress_interface, fields
FROM `+table+` WHERE end_ts = $1 AND start_ts = $2 AND received = $3 AND exporter = $4 AND observation_domain = $5
	AND src = $6 AND dst = $7 AND src_port = $8 AND dst_port = $9 AND protocol = $10 AND bytes = $11::UBIGINT LIMIT 1`,
		k.End, k.Start, k.Received, k.Exporter, k.Domain, k.Src, k.Dst, k.SrcPort, k.DstPort, k.Protocol, strconv.FormatUint(k.Bytes, 10))
	var d flowdata.FlowDetail
	var postSrc, postDst sql.NullString
	var fields []byte
	// scanFlowItem reads the list columns; the detail columns follow them.
	scan := scanFunc(func(dest ...any) error {
		return row.Scan(append(dest, &d.ExportTime, &d.TimeEstimated, &postSrc, &postDst, &d.PostNATSrcPort, &d.PostNATDstPort,
			&d.IngressInterface, &d.EgressInterface, &fields)...)
	})
	item, err := s.scanFlowItem(scan)
	if errors.Is(err, sql.ErrNoRows) {
		return flowdata.FlowDetail{}, flowdata.ErrNotFound
	}
	if err != nil {
		return flowdata.FlowDetail{}, err
	}
	d.FlowItem, d.ObservationDomain, d.Received = item, k.Domain, k.Received
	d.ExportTime = d.ExportTime.UTC()
	d.PostNATSrc, d.PostNATDst = postSrc.String, postDst.String
	if d.Fields, err = flow.DescribeFields(fields); err != nil {
		d.Fields, d.FieldsError = []flow.FieldView{}, err.Error()
	}
	d.Biflow = flowdata.BiflowHalf(d)
	return d, nil
}

// scanFunc adapts a function to the Scan method scanFlowItem needs.
type scanFunc func(dest ...any) error

func (f scanFunc) Scan(dest ...any) error { return f(dest...) }
