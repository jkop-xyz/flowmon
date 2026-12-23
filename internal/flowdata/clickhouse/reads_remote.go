package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// Top Remote IPs and the Remote IP page (ADR 0004). A short recent range is answered from
// raw Flows, exactly. A longer one reads the built lists (top_remote_hour or _day) up to
// the newest period built, and raw Flows for the rest, and says it is approximate.

// remoteFilter narrows the rows that answer a Remote IPs query.
type remoteFilter struct {
	exporter, remote netip.Addr
	// hosts limits rows to these Local Hosts when byHost is set (none matches nothing).
	hosts  []string
	byHost bool
}

// where is the filter as conditions on the columns named by host and peer.
func (f remoteFilter) where(a *args, host, peer string) string {
	var w string
	if f.exporter.IsValid() {
		w += ` AND exporter = ` + a.add(f.exporter.String())
	}
	if f.remote.IsValid() {
		w += ` AND ` + peer + ` = ` + a.add(f.remote.String())
	}
	if f.byHost {
		if len(f.hosts) == 0 {
			return w + ` AND 0`
		}
		w += ` AND ` + host + ` IN ` + a.add(f.hosts)
	}
	return w
}

// remoteRawSQL selects, per raw Flow with a Remote IP overlapping [w0, w1), its share of
// bytes inside the window, spread over its duration like Rollups are, and counts the Flow
// if it ended in the window, as the Top Remote IPs build does. Columns are those of
// remoteListSQL.
func (s *Store) remoteRawSQL(a *args, w0, w1 time.Time, f remoteFilter) string {
	inWin, share := windowShare(w0, w1)
	// Flows are filed by end time and spread over at most rollup.MaxSpread, so a Flow
	// that overlaps the window ends before w1 plus that.
	return fmt.Sprintf(`SELECT exporter, lh, leh, pr AS peer, pc, pa, sh * if(direction = 1, b, 0) AS rx, sh * if(direction = 2, b, 0) AS tx, fl AS flows,
		sh * if(sampling_rate > 1, b, 0) AS est
FROM (SELECT exporter, ifNull(local_host, '') AS lh, local_is_exporter_host AS leh, ifNull(peer, '') AS pr, peer_country AS pc, peer_asn AS pa,
		direction, sampling_rate, toFloat64(bytes) AS b, %[1]s AS sh, if(%[2]s, 1.0, 0.0) AS fl
	FROM %[3]s
	WHERE direction IN (1, 2) AND end_ts >= %[4]s AND start_ts < %[5]s AND end_ts < %[6]s%[7]s)
WHERE sh > 0 OR fl > 0`, share, inWin, s.qual("flows"), micro(w0), micro(w1), micro(w1.Add(rollup.MaxSpread)), f.where(a, "local_host", "peer"))
}

// windowShare returns SQL for whether a raw Flow ended in [w0, w1) and for its share of
// bytes inside it, spread over its duration like Rollups are.
func windowShare(w0, w1 time.Time) (inWin, share string) {
	dur := `(toUnixTimestamp64Micro(end_ts) - toUnixTimestamp64Micro(start_ts))`
	inWin = fmt.Sprintf(`(end_ts >= %s AND end_ts < %s)`, micro(w0), micro(w1))
	share = fmt.Sprintf(`if(%[1]s <= 0 OR %[1]s > %[2]d, if(%[3]s, 1.0, 0.0),
		toFloat64(least(toUnixTimestamp64Micro(end_ts), %[4]d) - greatest(toUnixTimestamp64Micro(start_ts), %[5]d)) / %[1]s)`,
		dur, rollup.MaxSpread.Microseconds(), inWin, w1.UnixMicro(), w0.UnixMicro())
	return inWin, share
}

// remoteListSQL selects the lists' rows of the periods in [from, to), in the columns of
// remoteRawSQL.
func (s *Store) remoteListSQL(a *args, gran string, from, to time.Time, f remoteFilter) string {
	return fmt.Sprintf(`SELECT exporter, local_host AS lh, local_is_exporter_host AS leh, remote_ip AS peer, peer_country AS pc, peer_asn AS pa,
	bytes_rx AS rx, bytes_tx AS tx, flows, estimated_rx + estimated_tx AS est
FROM %s WHERE period >= %s AND period < %s%s`, s.qual(specByTable[topTable(gran)].name), micro(from), micro(to), f.where(a, "local_host", "remote_ip"))
}

// remoteSource builds the union that answers a query over [from, to), and says how it was
// answered. The union has the columns exporter, lh, leh, peer, pc, pa, rx, tx, flows, est.
func (s *Store) remoteSource(ctx context.Context, a *args, from, to, now time.Time, f remoteFilter) (string, flowdata.Coverage, error) {
	from, to = from.UTC(), to.UTC()
	cov := flowdata.Coverage{From: from, To: to, Source: flowdata.SourceRaw}
	days, err := s.Days(ctx, flowdata.TableFlows)
	if err != nil {
		return "", cov, err
	}
	var rawFrom time.Time
	if len(days) > 0 {
		rawFrom = days[0]
		cov.RawFrom = &rawFrom
	}
	if !rawFrom.IsZero() && !from.Before(rawFrom) && to.Sub(from) <= flowdata.RawRemoteRange {
		return s.remoteRawSQL(a, from, to, f), cov, nil
	}

	gran, src := "hour", flowdata.SourceHour
	if from.Before(now.Add(-flowdata.TopRemoteHourRetention)) {
		gran, src = "day", flowdata.SourceDay
	}
	cov.Source, cov.Approximate = src, true
	size := periodSize(gran)
	// Lists cover whole periods up to the newest one built; raw Flows cover the rest.
	var oldest, newestEnd time.Time
	s.mu.Lock()
	for p := range s.topBuilt {
		if p.gran != gran {
			continue
		}
		st := p.start()
		if oldest.IsZero() || st.Before(oldest) {
			oldest = st
		}
		if end := st.Add(size); end.After(newestEnd) && !end.After(to.Add(size)) {
			newestEnd = end
		}
	}
	s.mu.Unlock()
	var parts []string
	tail := from
	if !oldest.IsZero() {
		cov.ListsFrom = &oldest
		end := newestEnd
		if to.Before(end) {
			end = to
		}
		parts = append(parts, s.remoteListSQL(a, gran, from.Truncate(size), end, f))
		cov.CountLists(size, newestEnd)
		if newestEnd.After(tail) {
			tail = newestEnd
		}
	}
	if tail.Before(to) {
		parts = append(parts, s.remoteRawSQL(a, tail, to, f))
	}
	return strings.Join(parts, "\nUNION ALL\n"), cov, nil
}

// remoteOrder is each ranking's column; ties go to the larger total.
var remoteOrder = map[flowdata.RemoteSort]string{
	"": "rx + tx", flowdata.RemoteSortTotal: "rx + tx", flowdata.RemoteSortReceived: "rx", flowdata.RemoteSortSent: "tx",
	flowdata.RemoteSortFlows: "flows", flowdata.RemoteSortLocalHosts: "hosts",
}

func remoteNow(q flowdata.RemoteQuery) time.Time {
	if q.Now.IsZero() {
		return time.Now()
	}
	return q.Now
}

// RemoteCoverage says which time an answer to q counts, and from what.
func (s *Store) RemoteCoverage(ctx context.Context, q flowdata.RemoteQuery) (flowdata.Coverage, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.Coverage{}, flowdata.ErrInvalidRange
	}
	_, cov, err := s.remoteSource(ctx, &args{}, q.From, q.To, remoteNow(q), remoteFilter{})
	return cov, err
}

// TopRemoteIPs ranks Remote IPs by bytes or Flow count. Short recent ranges are exact, from
// raw Flows; others use Top Remote IPs lists and are approximate.
func (s *Store) TopRemoteIPs(ctx context.Context, q flowdata.RemoteQuery) (flowdata.RemoteResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.RemoteResult{}, flowdata.ErrInvalidRange
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, flowdata.MaxTopLimit)
	col, ok := remoteOrder[q.Sort]
	if !ok {
		return flowdata.RemoteResult{}, flowdata.ErrUnknownRemoteSort
	}
	var a args
	src, cov, err := s.remoteSource(ctx, &a, q.From, q.To, remoteNow(q), remoteFilter{exporter: q.Exporter, hosts: q.LocalHosts, byHost: q.LocalHosts != nil})
	res := flowdata.RemoteResult{Coverage: cov, Items: []flowdata.RemoteItem{}}
	if err != nil {
		return flowdata.RemoteResult{}, err
	}
	dir := "DESC"
	if q.Asc {
		dir = "ASC"
	}
	// One row per Remote IP, then the totals over all of them beside each row. The row of
	// peer '' is what the lists summed as "other"; it is ranked last and not listed.
	query := fmt.Sprintf(`WITH g AS (SELECT peer, max(pc) AS pc, max(pa) AS pa, sum(rx) AS rx, sum(tx) AS tx, sum(flows) AS flows,
	uniqExact(lh) AS hosts, sum(est) AS est FROM (%s) GROUP BY peer)
SELECT peer, pc, pa, rx, tx, flows, hosts, sum(rx + tx) OVER () AS total, sumIf(rx + tx, peer = '') OVER () AS other,
	est, sum(est) OVER () AS total_est, countIf(peer != '') OVER () AS n
FROM g ORDER BY peer = '', %s %s, rx + tx DESC, flows DESC, peer LIMIT %d`, src, col, dir, q.Limit+1)
	rows, err := s.read.Query(s.rctx(ctx), query, a...)
	if err != nil {
		return flowdata.RemoteResult{}, fmt.Errorf("top Remote IPs query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var it flowdata.RemoteItem
		var hosts, n uint64
		if err := rows.Scan(&it.RemoteIP, &it.Country, &it.ASN, &it.ReceivedBytes, &it.SentBytes, &it.Flows, &hosts,
			&res.TotalBytes, &res.OtherBytes, &it.EstimatedBytes, &res.EstimatedBytes, &n); err != nil {
			return flowdata.RemoteResult{}, err
		}
		res.Count = int(n)
		if it.RemoteIP == "" || len(res.Items) == q.Limit {
			continue
		}
		it.LocalHosts = int(hosts)
		it.TotalBytes = it.ReceivedBytes + it.SentBytes
		if it.ASN != 0 {
			it.ASNOrg = s.ASNName(it.ASN)
		}
		res.Items = append(res.Items, it)
	}
	return res, rows.Err()
}

// RemoteIP describes one Remote IP over [from, to).
func (s *Store) RemoteIP(ctx context.Context, ip netip.Addr, q flowdata.RemoteQuery) (flowdata.RemoteDetail, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.RemoteDetail{}, flowdata.ErrInvalidRange
	}
	var a args
	src, cov, err := s.remoteSource(ctx, &a, q.From, q.To, remoteNow(q), remoteFilter{exporter: q.Exporter, remote: ip})
	if err != nil {
		return flowdata.RemoteDetail{}, err
	}
	d := flowdata.RemoteDetail{Coverage: cov, RemoteIP: ip.String(), LocalHosts: []flowdata.RemoteHost{}}
	query := fmt.Sprintf(`SELECT lh, max(leh), sum(rx) AS rx, sum(tx) AS tx, sum(flows), max(pc), max(pa), sum(est)
FROM (%s) GROUP BY lh ORDER BY rx + tx DESC, lh`, src)
	rows, err := s.read.Query(s.rctx(ctx), query, a...)
	if err != nil {
		return flowdata.RemoteDetail{}, fmt.Errorf("remote IP query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h flowdata.RemoteHost
		var country string
		var asn uint32
		if err := rows.Scan(&h.Host, &h.LocalIsExporterHost, &h.ReceivedBytes, &h.SentBytes, &h.Flows, &country, &asn, &h.EstimatedBytes); err != nil {
			return flowdata.RemoteDetail{}, err
		}
		h.TotalBytes = h.ReceivedBytes + h.SentBytes
		d.ReceivedBytes += h.ReceivedBytes
		d.SentBytes += h.SentBytes
		d.Flows += h.Flows
		d.EstimatedBytes += h.EstimatedBytes
		d.Country = max(d.Country, country)
		d.ASN = max(d.ASN, asn)
		d.LocalHosts = append(d.LocalHosts, h)
	}
	if d.ASN != 0 {
		d.ASNOrg = s.ASNName(d.ASN)
	}
	return d, rows.Err()
}
