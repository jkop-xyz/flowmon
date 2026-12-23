package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// Top Remote IPs (ADR 0004). Rollups leave Remote IPs out to stay small, so the busiest
// Remote IPs are kept separately: per hour and per day, for each Exporter and Local Host,
// the top TopRemoteKeep Remote IPs by bytes and the top TopRemoteKeep by Flow count, with
// the rest summed into one "other" row (remote_ip ''), so each period still adds up to the
// total. A period is built from raw Flows once its Watermark has passed, and built again
// if late Flows or reprocessing change it afterwards.

type period struct {
	gran string // "hour" or "day"
	unix int64
}

func periodSize(gran string) time.Duration {
	if gran == "day" {
		return 24 * time.Hour
	}
	return time.Hour
}

func (p period) start() time.Time { return time.Unix(p.unix, 0).UTC() }

const topRemoteMigration = `CREATE TABLE top_remote (
	granularity VARCHAR NOT NULL,
	period TIMESTAMP NOT NULL,
	exporter VARCHAR NOT NULL,
	local_host VARCHAR NOT NULL,
	local_is_exporter_host BOOLEAN NOT NULL,
	remote_ip VARCHAR NOT NULL,
	peer_country VARCHAR NOT NULL,
	peer_asn UINTEGER NOT NULL,
	bytes_rx DOUBLE NOT NULL,
	bytes_tx DOUBLE NOT NULL,
	packets_rx DOUBLE NOT NULL,
	packets_tx DOUBLE NOT NULL,
	flows DOUBLE NOT NULL
)`

// Migration 12 adds estimated_rx and estimated_tx DOUBLE DEFAULT 0 to top_remote: the
// bytes that are estimates from sampled Flows.

const topRemoteBuiltMigration = `CREATE TABLE top_remote_built (granularity VARCHAR NOT NULL, period TIMESTAMP NOT NULL, built_at TIMESTAMP NOT NULL, PRIMARY KEY (granularity, period))`

func (s *Store) loadTopRemoteBuilt(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT granularity, period, built_at FROM top_remote_built`)
	if err != nil {
		return fmt.Errorf("loading Top Remote IPs: %w", err)
	}
	builtAt := map[period]time.Time{}
	for rows.Next() {
		var g string
		var p, at time.Time
		if err := rows.Scan(&g, &p, &at); err != nil {
			rows.Close()
			return err
		}
		builtAt[period{g, p.UTC().Unix()}] = at.UTC()
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	s.mu.Lock()
	for p := range builtAt {
		s.topBuilt[p] = true
	}
	s.mu.Unlock()
	return s.markLateTopDirty(ctx, builtAt)
}

// markLateTopDirty marks built periods that raw Flows received after the build overlap,
// so they are built again. Writes mark them as they happen, but only in memory: a
// restart before the next build would otherwise keep those lists short for good (#61).
func (s *Store) markLateTopDirty(ctx context.Context, builtAt map[period]time.Time) error {
	if len(builtAt) == 0 {
		return nil
	}
	s.mu.Lock()
	tables := make([]string, 0, len(s.days))
	for name := range s.days {
		tables = append(tables, name)
	}
	s.mu.Unlock()
	for _, t := range tables {
		// Flows collapse to (first hour, last hour, newest arrival): a handful of rows.
		rows, err := s.db.QueryContext(ctx, `SELECT date_trunc('hour', start_ts), date_trunc('hour', end_ts), max(received)
			FROM `+t+` WHERE direction IN (1, 2) GROUP BY 1, 2`)
		if err != nil {
			return fmt.Errorf("checking %s for late Flows: %w", t, err)
		}
		for rows.Next() {
			var h0, h1, received time.Time
			if err := rows.Scan(&h0, &h1, &received); err != nil {
				rows.Close()
				return err
			}
			h0, h1, received = h0.UTC(), h1.UTC(), received.UTC()
			if h1.Sub(h0) > rollup.MaxSpread {
				h0 = h1 // all its bytes go to its end, as when lists are built
			}
			s.mu.Lock()
			for h := h0; !h.After(h1); h = h.Add(time.Hour) {
				for _, p := range []period{{"hour", h.Unix()}, {"day", h.Truncate(24 * time.Hour).Unix()}} {
					if at, ok := builtAt[p]; ok && received.After(at) {
						s.topDirty[p] = true
					}
				}
			}
			s.mu.Unlock()
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	return nil
}

// sqlArgs numbers positional parameters as they are added.
type sqlArgs struct{ args []any }

func (a *sqlArgs) add(v any) string {
	a.args = append(a.args, v)
	return fmt.Sprintf("$%d", len(a.args))
}

// remoteFilter narrows the rows that answer a Remote IPs query.
type remoteFilter struct {
	exporter, remote netip.Addr
	// hosts limits rows to these Local Hosts when byHost is set (none matches nothing).
	hosts  []string
	byHost bool
}

// where returns the filter as SQL conditions; peer is the Remote IP column.
func (f remoteFilter) where(a *sqlArgs, peer string) string {
	var w string
	if f.exporter.IsValid() {
		w += ` AND exporter = ` + a.add(f.exporter.String())
	}
	if f.remote.IsValid() {
		w += ` AND ` + peer + ` = ` + a.add(f.remote.String())
	}
	if f.byHost {
		w += ` AND ` + inList(a, "local_host", f.hosts)
	}
	return w
}

// inList is "col IN (…)" over values, or FALSE when there are none.
func inList(a *sqlArgs, col string, values []string) string {
	if len(values) == 0 {
		return `FALSE`
	}
	ps := make([]string, len(values))
	for i, v := range values {
		ps[i] = a.add(v)
	}
	return col + ` IN (` + strings.Join(ps, ", ") + `)`
}

// rawRemoteSQL selects, per raw Flow with a Remote IP overlapping [w0, w1), its share of
// bytes and packets inside the window, spread over its duration like Rollups are, and
// counts the Flow if it ended in the window. It returns "" when no raw table applies.
func (s *Store) rawRemoteSQL(a *sqlArgs, w0, w1 time.Time, f remoteFilter) string {
	// Flows are filed by end time and spread over at most rollup.MaxSpread.
	tables := s.tablesFor(w0, w1.Add(rollup.MaxSpread))
	if len(tables) == 0 {
		return ""
	}
	p0, p1 := a.add(w0.UTC()), a.add(w1.UTC())
	where := fmt.Sprintf(`direction IN (1, 2) AND end_ts >= %s AND start_ts < %s`, p0, p1) + f.where(a, "peer")
	inWindow, share := windowShare(p0, p1)
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf(`SELECT exporter, local_host, local_is_exporter_host, peer, peer_country, peer_asn, direction, bytes, packets,
			coalesce(sampling_rate, 0) > 1 AS sampled, %s AS share, CASE WHEN %s THEN 1.0 ELSE 0.0 END AS flows FROM %s WHERE %s`, share, inWindow, t, where))
	}
	return `SELECT exporter, local_host, local_is_exporter_host, peer, coalesce(peer_country, '') AS peer_country, coalesce(peer_asn, 0)::UINTEGER AS peer_asn,
		share * CASE WHEN direction = 1 THEN bytes ELSE 0 END AS rx, share * CASE WHEN direction = 2 THEN bytes ELSE 0 END AS tx,
		share * CASE WHEN direction = 1 THEN packets ELSE 0 END AS prx, share * CASE WHEN direction = 2 THEN packets ELSE 0 END AS ptx, flows,
		share * CASE WHEN direction = 1 AND sampled THEN bytes ELSE 0 END AS erx, share * CASE WHEN direction = 2 AND sampled THEN bytes ELSE 0 END AS etx
		FROM (` + strings.Join(parts, "\nUNION ALL\n") + `) WHERE share > 0 OR flows > 0`
}

// windowShare returns SQL for whether a raw Flow ended in [p0, p1) and for its share of
// bytes inside it, spread over its duration like Rollups are. p0 and p1 are placeholders.
func windowShare(p0, p1 string) (inWindow, share string) {
	spread := fmt.Sprintf(`INTERVAL %d SECOND`, int(rollup.MaxSpread.Seconds()))
	inWindow = fmt.Sprintf(`(end_ts >= %s AND end_ts < %s)`, p0, p1)
	share = fmt.Sprintf(`CASE WHEN end_ts <= start_ts OR end_ts - start_ts > %s
		THEN CASE WHEN %s THEN 1.0 ELSE 0.0 END
		ELSE date_diff('microsecond', greatest(start_ts, %s), least(end_ts, %s))::DOUBLE / date_diff('microsecond', start_ts, end_ts) END`,
		spread, inWindow, p0, p1)
	return inWindow, share
}

// buildTopRemote (re)builds one period from raw Flows.
func (s *Store) buildTopRemote(ctx context.Context, p period) error {
	s.file.Lock()
	defer s.file.Unlock()
	start := p.start()
	a := &sqlArgs{}
	src := s.rawRemoteSQL(a, start, start.Add(periodSize(p.gran)), remoteFilter{})

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM top_remote WHERE granularity = ? AND period = ?`, p.gran, start); err != nil {
		return fmt.Errorf("building Top Remote IPs: %w", err)
	}
	if src != "" {
		g, ps := a.add(p.gran), a.add(start)
		q := fmt.Sprintf(`INSERT INTO top_remote
WITH f AS (%[1]s),
g AS (SELECT exporter, local_host, bool_or(local_is_exporter_host) AS leh, peer, max(peer_country) AS pc, max(peer_asn) AS pa,
	sum(rx) AS rx, sum(tx) AS tx, sum(prx) AS prx, sum(ptx) AS ptx, sum(flows) AS flows, sum(erx) AS erx, sum(etx) AS etx
	FROM f GROUP BY exporter, local_host, peer),
r AS (SELECT *,
	row_number() OVER (PARTITION BY exporter, local_host ORDER BY rx + tx DESC, peer) <= %[4]d
	OR row_number() OVER (PARTITION BY exporter, local_host ORDER BY flows DESC, rx + tx DESC, peer) <= %[4]d AS keep
	FROM g),
k AS (SELECT *, CASE WHEN keep THEN peer ELSE '' END AS rip, CASE WHEN keep THEN pc ELSE '' END AS rpc,
	CASE WHEN keep THEN pa ELSE 0 END::UINTEGER AS rpa FROM r)
SELECT %[2]s, %[3]s, exporter, local_host, bool_or(leh), rip, rpc, rpa, sum(rx), sum(tx), sum(prx), sum(ptx), sum(flows), sum(erx), sum(etx)
FROM k GROUP BY exporter, local_host, rip, rpc, rpa`, src, g, ps, flowdata.TopRemoteKeep)
		if _, err := tx.ExecContext(ctx, q, a.args...); err != nil {
			return fmt.Errorf("building Top Remote IPs: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO top_remote_built VALUES (?, ?, ?)
		ON CONFLICT (granularity, period) DO UPDATE SET built_at = excluded.built_at`, p.gran, start, time.Now().UTC()); err != nil {
		return fmt.Errorf("building Top Remote IPs: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	s.topBuilt[p] = true
	delete(s.topDirty, p)
	s.mu.Unlock()
	return nil
}

// BuildTopRemote builds every hour and day of Top Remote IPs that is complete (its end
// is more than watermark before now) and not built yet, or changed since. Only periods
// with raw Flows can be built. It returns how many periods were built.
func (s *Store) BuildTopRemote(ctx context.Context, now time.Time, watermark time.Duration) (int, error) {
	days := s.rawDays(time.Time{})
	if len(days) == 0 {
		return 0, nil
	}
	complete := now.Add(-watermark).UTC()
	var due []period
	s.mu.Lock()
	first := days[0]
	if cut := now.Add(-flowdata.TopRemoteHourRetention).UTC().Truncate(time.Hour); first.Before(cut) {
		first = cut
	}
	for h := first.Truncate(time.Hour); !h.Add(time.Hour).After(complete); h = h.Add(time.Hour) {
		if p := (period{"hour", h.Unix()}); !s.topBuilt[p] || s.topDirty[p] {
			due = append(due, p)
		}
	}
	for d := days[0]; !d.Add(24 * time.Hour).After(complete); d = d.Add(24 * time.Hour) {
		if p := (period{"day", d.Unix()}); !s.topBuilt[p] || s.topDirty[p] {
			due = append(due, p)
		}
	}
	s.mu.Unlock()
	for i, p := range due {
		if err := s.buildTopRemote(ctx, p); err != nil {
			return i, err
		}
	}
	return len(due), nil
}

// markTopDirty marks built periods that Flows with a Remote IP add to, so they are built
// again. Periods not built yet need nothing: they are built from raw Flows later.
func (s *Store) markTopDirty(flows []rollupSpan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.topBuilt) == 0 {
		return
	}
	for _, f := range flows {
		for _, gran := range []string{"hour", "day"} {
			size := periodSize(gran)
			for b := f.start.Truncate(size); !b.After(f.end); b = b.Add(size) {
				if p := (period{gran, b.Unix()}); s.topBuilt[p] {
					s.topDirty[p] = true
				}
			}
		}
	}
}

// rollupSpan is the time range a Flow's bytes are spread over.
type rollupSpan struct{ start, end time.Time }

// markTopDirtyFrom marks every built period that ends after from, after reprocessing.
func (s *Store) markTopDirtyFrom(from time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.topBuilt {
		if p.start().Add(periodSize(p.gran)).After(from) {
			s.topDirty[p] = true
		}
	}
}

// remoteOrder is each ranking's column; ties go to the larger total.
var remoteOrder = map[flowdata.RemoteSort]string{
	"": "rx + tx", flowdata.RemoteSortTotal: "rx + tx", flowdata.RemoteSortReceived: "rx", flowdata.RemoteSortSent: "tx",
	flowdata.RemoteSortFlows: "flows", flowdata.RemoteSortLocalHosts: "hosts",
}

// remoteSource builds the union of list rows and raw Flows that answers a query over
// [from, to), and says how it was answered.
func (s *Store) remoteSource(a *sqlArgs, from, to, now time.Time, f remoteFilter) (string, flowdata.Coverage) {
	from, to = from.UTC(), to.UTC()
	cov := flowdata.Coverage{From: from, To: to, Source: flowdata.SourceRaw}
	days := s.rawDays(time.Time{})
	var rawFrom time.Time
	if len(days) > 0 {
		rawFrom = days[0]
		cov.RawFrom = &rawFrom
	}
	rawCols := `exporter, local_host, local_is_exporter_host, peer, peer_country, peer_asn, rx, tx, flows, erx + etx AS est`
	if !rawFrom.IsZero() && !from.Before(rawFrom) && to.Sub(from) <= flowdata.RawRemoteRange {
		raw := s.rawRemoteSQL(a, from, to, f)
		if raw == "" {
			return "", cov
		}
		return `SELECT ` + rawCols + ` FROM (` + raw + `)`, cov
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
		where := fmt.Sprintf(`granularity = %s AND period >= %s AND period < %s`, a.add(gran), a.add(from.Truncate(size)), a.add(minTime(to, newestEnd))) +
			f.where(a, "remote_ip")
		parts = append(parts, `SELECT exporter, local_host, local_is_exporter_host, remote_ip AS peer, peer_country, peer_asn, bytes_rx AS rx, bytes_tx AS tx, flows,
			estimated_rx + estimated_tx AS est FROM top_remote WHERE `+where)
		cov.CountLists(size, newestEnd)
		if newestEnd.After(tail) {
			tail = newestEnd
		}
	}
	if tail.Before(to) {
		if raw := s.rawRemoteSQL(a, tail, to, f); raw != "" {
			parts = append(parts, `SELECT `+rawCols+` FROM (`+raw+`)`)
		}
	}
	if len(parts) == 0 {
		return "", cov
	}
	return strings.Join(parts, "\nUNION ALL\n"), cov
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func remoteNow(q flowdata.RemoteQuery) time.Time {
	if q.Now.IsZero() {
		return time.Now()
	}
	return q.Now
}

// RemoteCoverage says which time an answer to q counts, and from what.
func (s *Store) RemoteCoverage(_ context.Context, q flowdata.RemoteQuery) (flowdata.Coverage, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.Coverage{}, flowdata.ErrInvalidRange
	}
	_, cov := s.remoteSource(&sqlArgs{}, q.From, q.To, remoteNow(q), remoteFilter{})
	return cov, nil
}

// TopRemoteIPs ranks Remote IPs by bytes or Flow count. Short recent ranges are exact,
// from raw Flows; others use Top Remote IPs lists and are approximate.
func (s *Store) TopRemoteIPs(ctx context.Context, q flowdata.RemoteQuery) (flowdata.RemoteResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.RemoteResult{}, flowdata.ErrInvalidRange
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, flowdata.MaxTopLimit)
	a := &sqlArgs{}
	src, cov := s.remoteSource(a, q.From, q.To, remoteNow(q), remoteFilter{exporter: q.Exporter, hosts: q.LocalHosts, byHost: q.LocalHosts != nil})
	res := flowdata.RemoteResult{Coverage: cov, Items: []flowdata.RemoteItem{}}
	if src == "" {
		return res, nil
	}
	col, ok := remoteOrder[q.Sort]
	if !ok {
		return flowdata.RemoteResult{}, flowdata.ErrUnknownRemoteSort
	}
	dir := "DESC"
	if q.Asc {
		dir = "ASC"
	}
	order := col + " " + dir + ", rx + tx DESC, flows DESC"
	query := fmt.Sprintf(`WITH u AS (%s),
g AS (SELECT peer, max(peer_country) AS pc, max(peer_asn) AS pa, sum(rx) AS rx, sum(tx) AS tx, sum(flows) AS flows,
	count(DISTINCT local_host) AS hosts, sum(est) AS est FROM u GROUP BY peer)
SELECT peer, pc, pa, rx, tx, flows, hosts, sum(rx + tx) OVER () AS total, coalesce(sum(CASE WHEN peer = '' THEN rx + tx END) OVER (), 0) AS other,
	est, sum(est) OVER () AS total_est, count(CASE WHEN peer <> '' THEN 1 END) OVER () AS n
FROM g ORDER BY peer = '', %s, peer LIMIT %d`, src, order, q.Limit+1)
	rows, err := s.db.QueryContext(ctx, query, a.args...)
	if err != nil {
		return flowdata.RemoteResult{}, fmt.Errorf("top Remote IPs query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var it flowdata.RemoteItem
		if err := rows.Scan(&it.RemoteIP, &it.Country, &it.ASN, &it.ReceivedBytes, &it.SentBytes, &it.Flows, &it.LocalHosts,
			&res.TotalBytes, &res.OtherBytes, &it.EstimatedBytes, &res.EstimatedBytes, &res.Count); err != nil {
			return flowdata.RemoteResult{}, err
		}
		if it.RemoteIP == "" || len(res.Items) == q.Limit {
			continue
		}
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
	a := &sqlArgs{}
	src, cov := s.remoteSource(a, q.From, q.To, remoteNow(q), remoteFilter{exporter: q.Exporter, remote: ip})
	d := flowdata.RemoteDetail{Coverage: cov, RemoteIP: ip.String(), LocalHosts: []flowdata.RemoteHost{}}
	if src == "" {
		return d, nil
	}
	query := fmt.Sprintf(`WITH u AS (%s)
SELECT local_host, bool_or(local_is_exporter_host), sum(rx) AS rx, sum(tx) AS tx, sum(flows) AS flows,
	max(peer_country), max(peer_asn), sum(est)
FROM u GROUP BY local_host ORDER BY sum(rx) + sum(tx) DESC, local_host`, src)
	rows, err := s.db.QueryContext(ctx, query, a.args...)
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
		if country > d.Country {
			d.Country = country
		}
		if asn > d.ASN {
			d.ASN = asn
		}
		d.LocalHosts = append(d.LocalHosts, h)
	}
	if d.ASN != 0 {
		d.ASNOrg = s.ASNName(d.ASN)
	}
	return d, rows.Err()
}

func (s *Store) sortedPeriods(gran string) []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []time.Time
	for p := range s.topBuilt {
		if p.gran == gran {
			out = append(out, p.start())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}
