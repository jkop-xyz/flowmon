package duckdb

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/ipfix"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

var sortColumns = map[flowdata.FlowSort]string{
	flowdata.SortEnd: "end_ts", flowdata.SortStart: "start_ts", flowdata.SortBytes: "bytes", flowdata.SortPackets: "packets",
	flowdata.SortDuration: "date_diff('millisecond', start_ts, end_ts)",
}

// flowKey identifies a raw Flow: raw Flows have no stored ID, and DuckDB row ids change
// when rows are deleted (reprocessing does). Identical Flows share a key; they are
// indistinguishable anyway.
type flowKey struct {
	exporter         string
	domain           uint32
	received         time.Time
	start, end       time.Time
	src, dst         string
	srcPort, dstPort uint16
	protocol         uint8
	bytes            uint64
}

func (k flowKey) String() string {
	s := strings.Join([]string{k.exporter, strconv.FormatUint(uint64(k.domain), 10),
		strconv.FormatInt(k.received.UnixMicro(), 10), strconv.FormatInt(k.start.UnixMicro(), 10), strconv.FormatInt(k.end.UnixMicro(), 10),
		k.src, k.dst, strconv.Itoa(int(k.srcPort)), strconv.Itoa(int(k.dstPort)), strconv.Itoa(int(k.protocol)),
		strconv.FormatUint(k.bytes, 10)}, "|")
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}

func parseFlowKey(id string) (flowKey, error) {
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return flowKey{}, flowdata.ErrNotFound
	}
	f := strings.Split(string(b), "|")
	if len(f) != 11 {
		return flowKey{}, flowdata.ErrNotFound
	}
	var micros [3]int64
	for i, j := range []int{2, 3, 4} {
		v, err := strconv.ParseInt(f[j], 10, 64)
		if err != nil {
			return flowKey{}, flowdata.ErrNotFound
		}
		micros[i] = v
	}
	// Bytes can pass the int64 limit: a counter is unsigned.
	var nums [5]uint64
	for i, j := range []int{1, 7, 8, 9, 10} {
		v, err := strconv.ParseUint(f[j], 10, 64)
		if err != nil {
			return flowKey{}, flowdata.ErrNotFound
		}
		nums[i] = v
	}
	return flowKey{exporter: f[0], domain: uint32(nums[0]), received: time.UnixMicro(micros[0]).UTC(),
		start: time.UnixMicro(micros[1]).UTC(), end: time.UnixMicro(micros[2]).UTC(), src: f[5], dst: f[6],
		srcPort: uint16(nums[1]), dstPort: uint16(nums[2]), protocol: uint8(nums[3]), bytes: nums[4]}, nil
}

// listColumns are the columns scanFlowItem reads.
const listColumns = `exporter, observation_domain, received, start_ts, end_ts, direction, src, dst, src_port, dst_port,
	local_host, local_is_exporter_host, local_port, peer, peer_port, protocol, bytes, packets,
	coalesce(peer_country, ''), coalesce(peer_asn, 0), coalesce(sampling_rate, 0), coalesce(domain, '')`

func (s *Store) scanFlowItem(rows interface{ Scan(...any) error }) (flowdata.FlowItem, error) {
	var f flowdata.FlowItem
	var k flowKey
	var dir uint8
	var local, peer sql.NullString
	if err := rows.Scan(&f.Exporter, &k.domain, &k.received, &f.Start, &f.End, &dir, &f.Src, &f.Dst, &f.SrcPort, &f.DstPort,
		&local, &f.LocalIsExporterHost, &f.LocalPort, &peer, &f.PeerPort, &f.Protocol, &f.Bytes, &f.Packets,
		&f.Country, &f.ASN, &f.SamplingRate, &f.Domain); err != nil {
		return f, err
	}
	f.Start, f.End, f.LocalHost, f.Peer = f.Start.UTC(), f.End.UTC(), local.String, peer.String
	f.Direction = flow.Direction(dir).String()
	f.ServicePort = flow.ServicePort(f.Protocol, f.SrcPort, f.DstPort)
	if f.LocalHost != "" {
		f.ServicePort = flow.ServicePort(f.Protocol, f.LocalPort, f.PeerPort)
	}
	if f.ASN != 0 {
		f.ASNOrg = s.ASNName(f.ASN)
	}
	k.exporter, k.received, k.start, k.end, k.src, k.dst = f.Exporter, k.received.UTC(), f.Start, f.End, f.Src, f.Dst
	k.srcPort, k.dstPort, k.protocol, k.bytes = f.SrcPort, f.DstPort, f.Protocol, f.Bytes
	f.ID = k.String()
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
	if q.Remote.IsValid() {
		w += ` AND direction IN (1, 2) AND peer = ` + a.add(q.Remote.Unmap().String())
	}
	if q.RemoteNet.IsValid() {
		w += ` AND direction IN (1, 2) AND ` + inIPv4Net(a, "peer", q.RemoteNet)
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
	if q.Device != "" {
		w += fmt.Sprintf(` AND (local_mac IN %[1]s OR (direction = 3 AND peer_mac IN %[1]s))`, macList(append([]string{q.Device}, q.DeviceMACs...)))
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
	query := fmt.Sprintf(`SELECT %s FROM (%s) ORDER BY %s %s, end_ts %[4]s, start_ts %[4]s, exporter, src, dst, src_port, dst_port, protocol, bytes, received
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

// Flow returns one raw Flow by the ID a list gave it, or ErrNotFound when it is gone
// (retention dropped its day, or reprocessing changed it).
func (s *Store) Flow(ctx context.Context, id string) (flowdata.FlowDetail, error) {
	k, err := parseFlowKey(id)
	if err != nil {
		return flowdata.FlowDetail{}, err
	}
	table := dayTable(k.end)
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
		k.end, k.start, k.received, k.exporter, k.domain, k.src, k.dst, k.srcPort, k.dstPort, k.protocol, strconv.FormatUint(k.bytes, 10))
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
	d.FlowItem, d.ObservationDomain, d.Received = item, k.domain, k.received
	d.ExportTime = d.ExportTime.UTC()
	d.PostNATSrc, d.PostNATDst = postSrc.String, postDst.String
	if d.Fields, err = flow.DescribeFields(fields); err != nil {
		d.Fields, d.FieldsError = []flow.FieldView{}, err.Error()
	}
	d.Biflow = biflowHalf(d)
	return d, nil
}

// biflowHalf says which direction of a biflow record a stored Flow is: the record's
// source address is the forward direction's.
func biflowHalf(d flowdata.FlowDetail) string {
	biflow, forward := false, false
	for _, f := range d.Fields {
		if f.Enterprise == ipfix.EnterpriseReverse {
			biflow = true
		}
		if f.Enterprise == 0 && (f.ID == 8 || f.ID == 27) && f.Value == d.Src {
			forward = true
		}
	}
	switch {
	case !biflow:
		return ""
	case forward:
		return "forward"
	}
	return "reverse"
}

// scanFunc adapts a function to the Scan method scanFlowItem needs.
type scanFunc func(dest ...any) error

func (f scanFunc) Scan(dest ...any) error { return f(dest...) }
