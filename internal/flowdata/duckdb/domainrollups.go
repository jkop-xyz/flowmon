package duckdb

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// Domain Rollups (ADR 0005) are traffic totals by Local Host, its Device and Registrable
// Domain, per minute and per hour, kept apart from the Rollups so domains don't multiply
// their size. Like Rollups, minute tables hold a UTC day and hour tables a UTC month,
// under the same retentions. Traffic with no domain is counted under "".
//
// They are built from raw Flows DomainRollupDelay after the Flows were received, once
// Domain Attribution has named Flows that arrived before their DNS lookup was polled,
// so a built total never changes. Each Flow is counted once: by when it was received.

// domainBuildChunk bounds how much one build reads, after Flowmon was off for a while.
const domainBuildChunk = time.Hour

const domainRollupColumns = `(
	bucket TIMESTAMP NOT NULL,
	exporter VARCHAR NOT NULL,
	local_host VARCHAR NOT NULL,
	local_mac VARCHAR NOT NULL,
	registrable VARCHAR NOT NULL,
	bytes_rx DOUBLE NOT NULL,
	bytes_tx DOUBLE NOT NULL,
	packets_rx DOUBLE NOT NULL,
	packets_tx DOUBLE NOT NULL,
	flows UBIGINT NOT NULL
)`

const domainKeyColumns = `bucket, exporter, local_host, local_mac, registrable`

// keyDomainsBuilt is the marker that records how far Domain Rollups are built: every
// Flow received before it is counted.
const keyDomainsBuilt = "domain_rollups_built"

func domainTable(g flowdata.Granularity, p time.Time) string {
	if g == flowdata.Hour {
		return "domain_hour_" + p.Format("200601")
	}
	return "domain_minute_" + p.Format("20060102")
}

// parseDomainTable reads a Domain Rollup table's name.
func parseDomainTable(name string) (flowdata.Granularity, time.Time, bool) {
	if rest, ok := strings.CutPrefix(name, "domain_hour_"); ok {
		p, err := time.Parse("200601", rest)
		return flowdata.Hour, p, err == nil
	}
	if rest, ok := strings.CutPrefix(name, "domain_minute_"); ok {
		p, err := time.Parse("20060102", rest)
		return flowdata.Minute, p, err == nil
	}
	return "", time.Time{}, false
}

func (s *Store) ensureDomainRollup(ctx context.Context, g flowdata.Granularity, period time.Time) (string, error) {
	name := domainTable(g, period)
	s.mu.Lock()
	exists := s.domainRollups[name]
	s.mu.Unlock()
	if exists {
		return name, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+name+` `+domainRollupColumns); err != nil {
		return "", fmt.Errorf("creating %s: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO domain_rollup_partitions VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, string(g), period, name); err != nil {
		return "", fmt.Errorf("registering %s: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.domainRollups[name] = true
	s.mu.Unlock()
	return name, nil
}

// DomainRollupsBuilt returns how far Domain Rollups are built: every Flow received before
// it is counted. Zero until the first build.
func (s *Store) DomainRollupsBuilt(ctx context.Context) (time.Time, error) {
	v, ok, err := s.marker(ctx, keyDomainsBuilt)
	if err != nil || !ok {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, v)
}

// BuildDomainRollups counts the Flows received up to now minus DomainRollupDelay that
// aren't counted yet. The first build starts at that point: domains start when this
// Flowmon starts counting them. It returns how many Flows it counted.
func (s *Store) BuildDomainRollups(ctx context.Context, now time.Time) (int, error) {
	s.domainMu.Lock()
	defer s.domainMu.Unlock()
	through := now.Add(-flowdata.DomainRollupDelay).UTC().Truncate(time.Minute)
	built, err := s.DomainRollupsBuilt(ctx)
	if err != nil {
		return 0, err
	}
	if built.IsZero() {
		return 0, s.setMarker(ctx, keyDomainsBuilt, through.Format(time.RFC3339Nano))
	}
	total := 0
	for built.Before(through) {
		end := built.Add(domainBuildChunk)
		if end.After(through) {
			end = through
		}
		n, err := s.buildDomainRollups(ctx, built, end)
		total += n
		if err != nil {
			return total, err
		}
		built = end
	}
	return total, nil
}

// buildDomainRollups counts the Flows received in [from, to) and records to as built, in one
// transaction, so a build that ends anywhere before the commit is made again from from.
func (s *Store) buildDomainRollups(ctx context.Context, from, to time.Time) (int, error) {
	if err := s.file.LockContext(ctx); err != nil {
		return 0, err
	}
	defer s.file.Unlock()
	flows, err := s.flowsForDomains(ctx, `received >= ? AND received < ?`, []any{from.UTC(), to.UTC()}, from.Add(-24*time.Hour), to.Add(flow.FutureLimit))
	if err != nil {
		return 0, err
	}
	parts := map[string][]flowdata.Row{}
	for _, g := range []flowdata.Granularity{flowdata.Minute, flowdata.Hour} {
		agg := map[domainKey]*domainMeasures{}
		addDomains(agg, flows, g, time.Time{}, maxDay)
		for k, m := range agg {
			// Its own transaction, which has to come before the one below.
			name, err := s.ensureDomainRollup(ctx, g, g.Period(k.bucket))
			if err != nil {
				return 0, err
			}
			parts[name] = append(parts[name], domainRow(k, m))
		}
	}
	err = s.inTx(ctx, func(conn *sql.Conn) error {
		for name, rows := range parts {
			if err := appendTo(conn, name, rows); err != nil {
				return err
			}
		}
		return saveMarker(ctx, conn, keyDomainsBuilt, to.Format(time.RFC3339Nano))
	})
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	for name := range parts {
		s.dirty[name] = true
	}
	s.mu.Unlock()
	return len(flows), nil
}

// flowsForDomains reads the Inbound and Outbound Flows that match where, with what Domain
// Rollups need, from the raw days that can hold Flows ending in [endFrom, endTo). args bind
// the placeholders of where.
func (s *Store) flowsForDomains(ctx context.Context, where string, args []any, endFrom, endTo time.Time) ([]flow.Flow, error) {
	var out []flow.Flow
	args = append(slices.Clip(args), uint8(flow.DirectionInbound), uint8(flow.DirectionOutbound))
	for _, t := range s.tablesFor(endFrom, endTo) {
		q := `SELECT exporter, local_host, local_mac, start_ts, end_ts, bytes, packets, direction, domain FROM ` + t +
			` WHERE ` + where + ` AND direction IN (?, ?) AND local_host IS NOT NULL`
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var f flow.Flow
			var exporter, local, mac string
			var dir uint8
			if err := rows.Scan(&exporter, &local, &mac, &f.Start, &f.End, &f.Bytes, &f.Packets, &dir, &f.Domain); err != nil {
				rows.Close()
				return nil, err
			}
			f.Exporter, _ = netip.ParseAddr(exporter)
			f.Local, _ = netip.ParseAddr(local)
			f.LocalMAC, _ = flow.ParseMAC(mac)
			f.Direction = flow.Direction(dir)
			out = append(out, f)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

type domainKey struct {
	bucket                                time.Time
	exporter, localHost, mac, registrable string
}

type domainMeasures struct {
	bytesRx, bytesTx, packetsRx, packetsTx float64
	flows                                  uint64
}

// addDomains adds flows' contributions to buckets in [from, to) to agg, spread over buckets
// as Rollups spread them.
func addDomains(agg map[domainKey]*domainMeasures, flows []flow.Flow, g flowdata.Granularity, from, to time.Time) {
	for i := range flows {
		f := &flows[i]
		reg := domains.Registrable(f.Domain)
		for _, r := range rollup.Contributions(f, g.Bucket()) {
			if r.Key.Bucket.Before(from) || !r.Key.Bucket.Before(to) {
				continue
			}
			k := domainKey{r.Key.Bucket, r.Key.Exporter, r.Key.LocalHost, r.Key.LocalMAC, reg}
			m := agg[k]
			if m == nil {
				m = &domainMeasures{}
				agg[k] = m
			}
			m.bytesRx += r.BytesRx
			m.bytesTx += r.BytesTx
			m.packetsRx += r.PacketsRx
			m.packetsTx += r.PacketsTx
			m.flows += r.Flows
		}
	}
}

func domainRow(k domainKey, m *domainMeasures) flowdata.Row {
	return flowdata.Row{k.bucket, k.exporter, k.localHost, k.mac, k.registrable, m.bytesRx, m.bytesTx, m.packetsRx, m.packetsTx, m.flows}
}

// RebuildDomainRollups recounts exporter's Flows from window on, after reprocessing
// rewrote them: a day at a time, its totals are replaced by those of the Flows already
// counted. The builder waits meanwhile, so it can't count Flows in between and lose them;
// ingest doesn't.
func (s *Store) RebuildDomainRollups(ctx context.Context, exporter netip.Addr, window time.Time) error {
	s.domainMu.Lock()
	defer s.domainMu.Unlock()
	built, err := s.DomainRollupsBuilt(ctx)
	if err != nil || built.IsZero() {
		return err
	}
	window = dayStart(window)
	end := window // the last day that has Flows or Domain Rollups
	for _, t := range []flowdata.Table{flowdata.TableFlows, flowdata.TableDomainMinute} {
		days, err := s.Days(ctx, t)
		if err != nil {
			return err
		}
		if len(days) > 0 && days[len(days)-1].After(end) {
			end = days[len(days)-1]
		}
	}
	others := func(batch []flowdata.Row) []flowdata.Row {
		return slices.DeleteFunc(batch, func(r flowdata.Row) bool { return r[1] == exporter.String() })
	}
	for day := window; !day.After(end); day = day.Add(24 * time.Hour) {
		next := day.Add(24 * time.Hour)
		minutes, hours := map[domainKey]*domainMeasures{}, map[domainKey]*domainMeasures{}
		// Flows that ended the next day reach back into this one. An hour of Flows is read
		// at a time, so a day of them is never in memory at once.
		for from := day; from.Before(next.Add(rollup.MaxSpread)); from = from.Add(time.Hour) {
			flows, err := s.flowsForDomains(ctx, `end_ts >= ? AND end_ts < ? AND received < ? AND exporter = ?`,
				[]any{from.UTC(), from.Add(time.Hour).UTC(), built, exporter.String()}, from, from.Add(time.Hour))
			if err != nil {
				return err
			}
			addDomains(minutes, flows, flowdata.Minute, day, next)
			addDomains(hours, flows, flowdata.Hour, day, next)
		}
		for t, agg := range map[flowdata.Table]map[domainKey]*domainMeasures{flowdata.TableDomainMinute: minutes, flowdata.TableDomainHour: hours} {
			p, err := s.partition(t, day)
			if err != nil {
				return err
			}
			if !p.exists && len(agg) == 0 {
				continue
			}
			err = s.RewriteDay(ctx, t, day, flowdata.Rewrite{
				Rows:    func(batch []flowdata.Row) ([]flowdata.Row, error) { return others(batch), nil },
				Arrived: others,
				Add: func(last bool) []flowdata.Row {
					if last {
						return nil
					}
					rows := make([]flowdata.Row, 0, len(agg))
					for k, m := range agg {
						rows = append(rows, domainRow(k, m))
					}
					return rows
				},
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) compactDomainTable(ctx context.Context, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	tmp := name + "_compact"
	for _, q := range []string{
		`DROP TABLE IF EXISTS ` + tmp,
		`CREATE TABLE ` + tmp + ` ` + domainRollupColumns,
		`INSERT INTO ` + tmp + ` SELECT ` + domainKeyColumns + `, sum(bytes_rx), sum(bytes_tx), sum(packets_rx), sum(packets_tx), sum(flows)::UBIGINT
			FROM ` + name + ` GROUP BY ` + domainKeyColumns,
		`DROP TABLE ` + name,
		`ALTER TABLE ` + tmp + ` RENAME TO ` + name,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("compacting %s: %w", name, err)
		}
	}
	return tx.Commit()
}

// TopDomains ranks Registrable Domains by bytes. Ranges of a day or more are answered
// from hour Domain Rollups, shorter ones from minute ones while those still hold the range.
func (s *Store) TopDomains(ctx context.Context, q flowdata.DomainQuery) (flowdata.DomainResult, error) {
	g, res, err := q.Rollups(ctx, s)
	if err != nil {
		return flowdata.DomainResult{}, err
	}
	from, to := res.From, res.To
	if built, err := s.DomainRollupsBuilt(ctx); err != nil {
		return res, err
	} else if !built.IsZero() {
		res.CountedThrough = &built
	}

	s.mu.Lock()
	var parts, all []string
	for name := range s.domainRollups {
		tg, p, ok := parseDomainTable(name)
		if !ok || tg != g {
			continue
		}
		all = append(all, name)
		if p.Before(to) && g.PeriodEnd(p).After(from) {
			parts = append(parts, `SELECT * FROM `+name)
		}
	}
	s.mu.Unlock()
	sort.Strings(all)
	if len(all) > 0 {
		var since time.Time
		if err := s.db.QueryRowContext(ctx, `SELECT min(bucket) FROM `+all[0]).Scan(&since); err == nil && !since.IsZero() {
			since = since.UTC()
			res.Since = &since
		}
	}
	if len(parts) == 0 {
		return res, nil
	}
	sort.Strings(parts)
	a := &sqlArgs{}
	where := fmt.Sprintf(`bucket >= %s AND bucket < %s`, a.add(from), a.add(to))
	if q.Exporter.IsValid() {
		where += ` AND exporter = ` + a.add(q.Exporter.String())
	}
	if q.LocalHosts != nil {
		where += ` AND ` + inList(a, "local_host", q.LocalHosts)
	}
	if q.Device != nil {
		where += ` AND ` + deviceWhere(a, q.Device, "local_mac", "local_host")
	}
	rows, err := s.db.QueryContext(ctx, `WITH d AS (SELECT * FROM (`+strings.Join(parts, ` UNION ALL `)+`) WHERE `+where+`),
		g AS (SELECT registrable, sum(bytes_rx) AS rx, sum(bytes_tx) AS tx, sum(flows)::UBIGINT AS flows,
			count(DISTINCT local_host) AS hosts, count(DISTINCT local_mac) FILTER (WHERE local_mac <> '') AS devices
			FROM d GROUP BY registrable)
		SELECT registrable, rx, tx, flows, hosts, devices, sum(rx + tx) OVER (), count(*) FILTER (WHERE registrable <> '') OVER ()
		FROM g ORDER BY rx + tx DESC, registrable LIMIT `+a.add(q.Limit), a.args...)
	if err != nil {
		return res, err
	}
	defer rows.Close()
	for rows.Next() {
		var it flowdata.DomainItem
		var total float64
		var count int
		if err := rows.Scan(&it.Registrable, &it.ReceivedBytes, &it.SentBytes, &it.Flows, &it.LocalHosts, &it.Devices, &total, &count); err != nil {
			return res, err
		}
		it.TotalBytes = it.ReceivedBytes + it.SentBytes
		res.Items = append(res.Items, it)
		res.TotalBytes, res.Count = total, count
	}
	return res, rows.Err()
}
