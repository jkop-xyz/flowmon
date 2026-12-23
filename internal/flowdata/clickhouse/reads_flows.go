package clickhouse

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"golang.org/x/sync/errgroup"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// The Flow Explorer's reads: a page of raw Flows, and one Flow in full. The raw table is
// ordered by end time, so a range of end times reads only the granules it needs.

// sortExprs are the ORDER BY expressions of each FlowSort.
var sortExprs = map[flowdata.FlowSort]string{
	flowdata.SortEnd: "end_ts", flowdata.SortStart: "start_ts", flowdata.SortBytes: "bytes", flowdata.SortPackets: "packets",
	flowdata.SortDuration: "dateDiff('millisecond', start_ts, end_ts)",
}

// itemColumns are the columns scanItem reads.
const itemColumns = "exporter, observation_domain, received, start_ts, end_ts, direction, src, dst, src_port, dst_port, " +
	"local_host, local_is_exporter_host, local_port, peer, peer_port, protocol, bytes, packets, peer_country, peer_asn, sampling_rate, domain"

// args collects the values of a query's `?` placeholders.
type args []any

func (a *args) add(v any) string {
	*a = append(*a, v)
	return "?"
}

// time is a time as the placeholder of a DateTime64(6, 'UTC') comparison.
func (a *args) time(t time.Time) string {
	return "fromUnixTimestamp64Micro(" + a.add(t.UTC().UnixMicro()) + ", 'UTC')"
}

// in is `col IN (...)` for values, or FALSE for none.
func (a *args) in(col string, values []string) string {
	if len(values) == 0 {
		return "0"
	}
	ps := make([]string, len(values))
	for i, v := range values {
		ps[i] = a.add(v)
	}
	return col + " IN (" + strings.Join(ps, ", ") + ")"
}

// deviceWhere is the condition that keeps the rows that count as a Device's: mac and host are
// the columns of a Local Host's MAC and address. A row without a Local Host matches by its MAC only.
// The first half lets the scan skip the rows of other Devices.
func deviceWhere(a *args, d *flowdata.DeviceTraffic, mac, host string) string {
	return "(" + a.in(mac, d.Candidates()) + " AND (" + a.in(mac, d.MACs) + " OR ifNull(" + a.in(host, d.Sole) + ", 0)))"
}

// flowWhere is the filters of q as SQL.
func flowWhere(q flowdata.FlowQuery, a *args) string {
	// Flows are filed by end time and last at most a few active timeouts, so only the days
	// up to the one after To (and the margin a long Flow is spread over) can hold one.
	last := q.To.UTC().Add(rollup.MaxSpread + time.Hour).Truncate(24 * time.Hour).Add(24 * time.Hour)
	w := []string{"end_ts >= " + a.time(q.From) + " AND end_ts < " + a.time(last), "start_ts < " + a.time(q.To)}
	if q.Exporter.IsValid() {
		w = append(w, "exporter = "+a.add(q.Exporter.String()))
	}
	if q.LocalHosts != nil {
		w = append(w, "("+a.in("local_host", q.LocalHosts)+" OR (direction = 3 AND "+a.in("peer", q.LocalHosts)+"))")
	}
	// With a Local Host or Device in the query, a Remote filter also keeps Internal Flows
	// between it and that address: the pair a Local Peer is.
	pair := q.LocalHosts != nil || q.Device != nil
	if q.Remote.IsValid() {
		ip := q.Remote.Unmap().String()
		if pair {
			w = append(w, "((direction IN (1, 2) AND peer = "+a.add(ip)+") OR (direction = 3 AND (peer = "+a.add(ip)+" OR local_host = "+a.add(ip)+")))")
		} else {
			w = append(w, "direction IN (1, 2) AND peer = "+a.add(ip))
		}
	}
	if q.RemoteNet.IsValid() {
		// isIPAddressInRange throws on an empty or zoned address, takes no Nullable on 24.8, and is
		// false for an address of the other family. An address here is NULL or written by addrValue,
		// which is never empty or zoned. The cast to plain text is for a LowCardinality column, whose
		// default value is evaluated too.
		in := func(col string) string {
			return "(" + col + " IS NOT NULL AND isIPAddressInRange(CAST(ifNull(" + col + ", '0.0.0.0') AS String), " + a.add(q.RemoteNet.Masked().String()) + "))"
		}
		if pair {
			w = append(w, "((direction IN (1, 2) AND "+in("peer")+") OR (direction = 3 AND ("+in("peer")+" OR "+in("local_host")+")))")
		} else {
			w = append(w, "direction IN (1, 2) AND "+in("peer"))
		}
	}
	if q.HasASN {
		w = append(w, "direction IN (1, 2) AND peer_asn = "+a.add(q.ASN))
	}
	if q.Country != "" {
		w = append(w, "peer_country = "+a.add(q.Country))
	}
	if q.HasProtocol {
		w = append(w, "protocol = "+a.add(q.Protocol))
	}
	if q.Domain != "" {
		w = append(w, "(domain = "+a.add(q.Domain)+" OR endsWith(domain, concat('.', "+a.add(q.Domain)+")))")
	}
	if q.Device != nil {
		w = append(w, "("+deviceWhere(a, q.Device, "local_mac", "local_host")+" OR (direction = 3 AND "+deviceWhere(a, q.Device, "peer_mac", "peer")+"))")
	}
	if q.NoDomain {
		w = append(w, "direction IN (1, 2) AND domain = ''")
	}
	if q.Port != 0 {
		var ps []string
		for _, c := range []string{"src_port", "dst_port", "post_nat_src_port", "post_nat_dst_port"} {
			ps = append(ps, c+" = "+a.add(q.Port))
		}
		w = append(w, "("+strings.Join(ps, " OR ")+")")
	}
	if len(q.Directions) > 0 {
		ds := make([]string, len(q.Directions))
		for i, d := range q.Directions {
			ds[i] = fmt.Sprint(uint8(d))
		}
		w = append(w, "direction IN ("+strings.Join(ds, ", ")+")")
	}
	return strings.Join(w, " AND ")
}

// Flows lists the raw Flows that match q, one page at a time.
func (s *Store) Flows(ctx context.Context, q flowdata.FlowQuery) (flowdata.FlowPage, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.FlowPage{}, flowdata.ErrInvalidRange
	}
	if q.Sort == "" {
		q.Sort = flowdata.SortEnd
	}
	order, ok := sortExprs[q.Sort]
	if !ok {
		return flowdata.FlowPage{}, flowdata.ErrUnknownSort
	}
	if q.Limit <= 0 || q.Limit > flowdata.MaxFlowList {
		q.Limit = 100
	}
	q.Offset = min(max(q.Offset, 0), flowdata.MaxFlowOffset)
	page := flowdata.FlowPage{Items: []flowdata.FlowItem{}}
	days, err := s.Days(ctx, flowdata.TableFlows)
	if err != nil {
		return flowdata.FlowPage{}, err
	}
	if len(days) == 0 {
		return page, nil
	}
	page.RawFrom = &days[0]

	var a args
	where := flowWhere(q, &a)
	tbl := s.table(specByTable[flowdata.TableFlows])
	// The count and the page read the same rows, so they run side by side.
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var total uint64
		if err := s.read.QueryRow(s.rctx(gctx), `SELECT count() FROM `+tbl+` WHERE `+where, []any(a)...).Scan(&total); err != nil {
			return fmt.Errorf("flows count: %w", err)
		}
		page.Total = int(total)
		return nil
	})
	g.Go(func() error {
		dir := "DESC"
		if q.Asc {
			dir = "ASC"
		}
		// Ties are broken by every key column, so pages don't overlap.
		query := fmt.Sprintf(`SELECT %s FROM %s WHERE %s
ORDER BY %s %s, end_ts %[5]s, start_ts %[5]s, exporter, src, dst, src_port, dst_port, protocol, bytes, observation_domain, received
LIMIT %d OFFSET %d`, itemColumns, tbl, where, order, dir, q.Limit, q.Offset)
		rows, err := s.read.Query(s.rctx(gctx), query, []any(a)...)
		if err != nil {
			return fmt.Errorf("flows query: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			f, err := s.scanItem(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, f)
		}
		return rows.Err()
	})
	if err := g.Wait(); err != nil {
		return flowdata.FlowPage{}, err
	}
	return page, nil
}

// groupArms are, for each grouping, the SELECTs over the matching Flows f whose rows are
// summed: each row's key, whether the key is an Internal Peer, and its Service. The arms
// of a UNION ALL must agree on types, hence the casts.
var groupArms = map[flowdata.FlowGroupBy][]string{
	flowdata.GroupLocalHost: {
		`SELECT toString(ifNull(local_host, '')) AS key, toUInt8(0) AS internal, toUInt8(0) AS proto, toUInt16(0) AS port, bytes, packets FROM f`,
		`SELECT toString(ifNull(peer, '')), toUInt8(0), toUInt8(0), toUInt16(0), bytes, packets FROM f WHERE direction = 3`,
	},
	flowdata.GroupPeer: {
		`SELECT toString(ifNull(peer, '')) AS key, toUInt8(direction = 3) AS internal, toUInt8(0) AS proto, toUInt16(0) AS port, bytes, packets FROM f`,
		`SELECT toString(ifNull(local_host, '')), toUInt8(1), toUInt8(0), toUInt16(0), bytes, packets FROM f WHERE direction = 3`,
	},
	flowdata.GroupService: {fmt.Sprintf(`SELECT '' AS key, toUInt8(0) AS internal, protocol AS proto,
	toUInt16(if(local_host IS NULL, %s, %s)) AS port, bytes, packets FROM f`, servicePortOf("src_port", "dst_port"), servicePortSQL)},
	flowdata.GroupExporter: {`SELECT toString(exporter) AS key, toUInt8(0) AS internal, toUInt8(0) AS proto, toUInt16(0) AS port, bytes, packets FROM f`},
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
	days, err := s.Days(ctx, flowdata.TableFlows)
	if err != nil {
		return flowdata.FlowGroupPage{}, err
	}
	if len(days) == 0 {
		return page, nil
	}
	page.RawFrom = &days[0]
	var a args
	where := flowWhere(q, &a)
	query := fmt.Sprintf(`WITH f AS (SELECT * FROM %s WHERE %s)
SELECT key, max(internal), proto, port, count(), sum(bytes), sum(packets), count() OVER ()
FROM (%s) GROUP BY key, proto, port ORDER BY 6 DESC, key, proto, port LIMIT %d`,
		s.table(specByTable[flowdata.TableFlows]), where, strings.Join(arms, "\nUNION ALL\n"), q.Limit)
	rows, err := s.read.Query(s.rctx(ctx), query, []any(a)...)
	if err != nil {
		return flowdata.FlowGroupPage{}, fmt.Errorf("flow groups: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var g flowdata.FlowGroup
		var internal uint8
		var total uint64
		if err := rows.Scan(&g.Key, &internal, &g.Protocol, &g.ServicePort, &g.Flows, &g.Bytes, &g.Packets, &total); err != nil {
			return flowdata.FlowGroupPage{}, fmt.Errorf("flow groups: %w", err)
		}
		g.Internal, page.Total = internal == 1, int(total)
		page.Groups = append(page.Groups, g)
	}
	return page, rows.Err()
}

// scanItem reads a row of itemColumns, plus the destinations that follow them.
func (s *Store) scanItem(rows driver.Rows, more ...any) (flowdata.FlowItem, error) {
	var f flowdata.FlowItem
	var domain uint32
	var received time.Time
	var dir uint8
	var local, peer *string
	dest := append([]any{&f.Exporter, &domain, &received, &f.Start, &f.End, &dir, &f.Src, &f.Dst, &f.SrcPort, &f.DstPort,
		&local, &f.LocalIsExporterHost, &f.LocalPort, &peer, &f.PeerPort, &f.Protocol, &f.Bytes, &f.Packets,
		&f.Country, &f.ASN, &f.SamplingRate, &f.Domain}, more...)
	if err := rows.Scan(dest...); err != nil {
		return f, err
	}
	if local != nil {
		f.LocalHost = *local
	}
	if peer != nil {
		f.Peer = *peer
	}
	if f.ASN != 0 {
		f.ASNOrg = s.ASNName(f.ASN)
	}
	f.Finish(dir, domain, received)
	return f, nil
}

// Flow returns one raw Flow by the ID a list gave it, or ErrNotFound when it is gone
// (retention dropped its day, or reprocessing changed it).
func (s *Store) Flow(ctx context.Context, id string) (flowdata.FlowDetail, error) {
	k, err := flowdata.ParseFlowKey(id)
	if err != nil {
		return flowdata.FlowDetail{}, err
	}
	var a args
	rows, err := s.read.Query(s.rctx(ctx), `SELECT `+itemColumns+`, export_time, time_estimated, post_nat_src, post_nat_dst,
	post_nat_src_port, post_nat_dst_port, ingress_interface, egress_interface, fields
FROM `+s.table(specByTable[flowdata.TableFlows])+` WHERE end_ts = `+a.time(k.End)+` AND start_ts = `+a.time(k.Start)+` AND received = `+a.time(k.Received)+`
	AND exporter = `+a.add(k.Exporter)+` AND observation_domain = `+a.add(k.Domain)+` AND src = `+a.add(k.Src)+` AND dst = `+a.add(k.Dst)+`
	AND src_port = `+a.add(k.SrcPort)+` AND dst_port = `+a.add(k.DstPort)+` AND protocol = `+a.add(k.Protocol)+` AND bytes = `+a.add(k.Bytes)+` LIMIT 1`, []any(a)...)
	if err != nil {
		return flowdata.FlowDetail{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return flowdata.FlowDetail{}, err
		}
		return flowdata.FlowDetail{}, flowdata.ErrNotFound
	}
	var d flowdata.FlowDetail
	var postSrc, postDst *string
	var fields string
	item, err := s.scanItem(rows, &d.ExportTime, &d.TimeEstimated, &postSrc, &postDst, &d.PostNATSrcPort, &d.PostNATDstPort,
		&d.IngressInterface, &d.EgressInterface, &fields)
	if err != nil {
		return flowdata.FlowDetail{}, err
	}
	d.FlowItem, d.ObservationDomain, d.Received = item, k.Domain, k.Received
	d.ExportTime = d.ExportTime.UTC()
	if postSrc != nil {
		d.PostNATSrc = *postSrc
	}
	if postDst != nil {
		d.PostNATDst = *postDst
	}
	if d.Fields, err = flow.DescribeFields([]byte(fields)); err != nil {
		d.Fields, d.FieldsError = []flow.FieldView{}, err.Error()
	}
	d.Biflow = flowdata.BiflowHalf(d)
	return d, nil
}
