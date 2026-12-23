package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"

	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/duckfile"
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

// buildDomainRollups counts the Flows received in [from, to) and records to as built.
func (s *Store) buildDomainRollups(ctx context.Context, from, to time.Time) (int, error) {
	s.file.Lock()
	defer s.file.Unlock()
	flows, err := s.flowsForDomains(ctx, `received >= ? AND received < ?`, from, to)
	if err != nil {
		return 0, err
	}
	if err := s.appendDomainRollups(ctx, flows); err != nil {
		return 0, err
	}
	return len(flows), s.setMarker(ctx, keyDomainsBuilt, to.Format(time.RFC3339Nano))
}

// flowsForDomains reads the Inbound and Outbound Flows matching where, with what Domain
// Rollups need. Flows are filed by end time, which follows received time closely, so the
// day before the first argument's day is read too.
func (s *Store) flowsForDomains(ctx context.Context, where string, from, to time.Time, args ...any) ([]flow.Flow, error) {
	var out []flow.Flow
	for _, t := range s.tablesFor(from.Add(-24*time.Hour), to) {
		q := `SELECT exporter, local_host, local_mac, start_ts, end_ts, bytes, packets, direction, domain FROM ` + t +
			` WHERE ` + where + ` AND direction IN (?, ?) AND local_host IS NOT NULL`
		rows, err := s.db.QueryContext(ctx, q, append(append([]any{from.UTC(), to.UTC()}, args...), uint8(flow.DirectionInbound), uint8(flow.DirectionOutbound))...)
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

// appendDomainRollups adds flows' contributions. The file lock must be held.
func (s *Store) appendDomainRollups(ctx context.Context, flows []flow.Flow) error {
	if len(flows) == 0 {
		return nil
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(dc any) error {
		for _, g := range []flowdata.Granularity{flowdata.Minute, flowdata.Hour} {
			agg := map[domainKey]*domainMeasures{}
			addDomains(agg, flows, g, time.Time{}, maxDay)
			byTable := map[string][]domainKey{}
			for k := range agg {
				name, err := s.ensureDomainRollup(ctx, g, g.Period(k.bucket))
				if err != nil {
					return err
				}
				byTable[name] = append(byTable[name], k)
			}
			for name, keys := range byTable {
				app, err := duckdb.NewAppenderFromConn(duckfile.Native(dc), "", name)
				if err != nil {
					return fmt.Errorf("appender for %s: %w", name, err)
				}
				for _, k := range keys {
					m := agg[k]
					if err := app.AppendRow(k.bucket, k.exporter, k.localHost, k.mac, k.registrable,
						m.bytesRx, m.bytesTx, m.packetsRx, m.packetsTx, m.flows); err != nil {
						_ = app.Close()
						return fmt.Errorf("appending to %s: %w", name, err)
					}
				}
				if err := app.Close(); err != nil {
					return fmt.Errorf("flushing %s: %w", name, err)
				}
				s.mu.Lock()
				s.dirty[name] = true
				s.mu.Unlock()
			}
		}
		return nil
	})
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
				from, from.Add(time.Hour), built, exporter.String())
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
						rows = append(rows, flowdata.Row{k.bucket, k.exporter, k.localHost, k.mac, k.registrable,
							m.bytesRx, m.bytesTx, m.packetsRx, m.packetsTx, m.flows})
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
	s.file.Lock()
	defer s.file.Unlock()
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
// from hour Domain Rollups, shorter ones from minute ones.
func (s *Store) TopDomains(ctx context.Context, q flowdata.DomainQuery) (flowdata.DomainResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.DomainResult{}, flowdata.ErrInvalidRange
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, flowdata.MaxTopLimit)
	g, source := flowdata.Minute, flowdata.SourceMinute
	if q.To.Sub(q.From) >= 24*time.Hour {
		g, source = flowdata.Hour, flowdata.SourceHour
	}
	from, to := q.From.UTC().Truncate(g.Bucket()), q.To.UTC()
	res := flowdata.DomainResult{From: from, To: to, Source: source, Items: []flowdata.DomainItem{}}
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
