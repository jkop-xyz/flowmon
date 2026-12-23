package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// Interface Counters (ADR 0005) are SNMP interface counter deltas per minute and per hour,
// in tables like the Rollups' (iface_minute_YYYYMMDD, iface_hour_YYYYMM, listed in
// iface_partitions) under the same retentions. seconds says how much of a bucket polling
// covered, so gaps show. Interfaces themselves are in snmp_interfaces.

const ifaceColumns = `(
	bucket TIMESTAMP NOT NULL,
	source VARCHAR NOT NULL,
	if_index UINTEGER NOT NULL,
	in_octets UBIGINT NOT NULL,
	out_octets UBIGINT NOT NULL,
	in_packets UBIGINT NOT NULL,
	out_packets UBIGINT NOT NULL,
	in_errors UBIGINT NOT NULL,
	out_errors UBIGINT NOT NULL,
	in_discards UBIGINT NOT NULL,
	out_discards UBIGINT NOT NULL,
	seconds DOUBLE NOT NULL
)`

const ifaceKeyColumns = `bucket, source, if_index`

const ifaceSums = `sum(in_octets)::UBIGINT, sum(out_octets)::UBIGINT, sum(in_packets)::UBIGINT, sum(out_packets)::UBIGINT,
	sum(in_errors)::UBIGINT, sum(out_errors)::UBIGINT, sum(in_discards)::UBIGINT, sum(out_discards)::UBIGINT, sum(seconds)`

func ifaceTable(g flowdata.Granularity, p time.Time) string {
	if g == flowdata.Hour {
		return "iface_hour_" + p.Format("200601")
	}
	return "iface_minute_" + p.Format("20060102")
}

func parseIfaceTable(name string) (flowdata.Granularity, time.Time, bool) {
	if rest, ok := strings.CutPrefix(name, "iface_hour_"); ok {
		p, err := time.Parse("200601", rest)
		return flowdata.Hour, p, err == nil
	}
	if rest, ok := strings.CutPrefix(name, "iface_minute_"); ok {
		p, err := time.Parse("20060102", rest)
		return flowdata.Minute, p, err == nil
	}
	return "", time.Time{}, false
}

func (s *Store) ensureIfaceTable(ctx context.Context, g flowdata.Granularity, period time.Time) (string, error) {
	name := ifaceTable(g, period)
	s.mu.Lock()
	exists := s.ifaceTables[name]
	s.mu.Unlock()
	if exists {
		return name, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+name+` `+ifaceColumns); err != nil {
		return "", fmt.Errorf("creating %s: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO iface_partitions VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, string(g), period, name); err != nil {
		return "", fmt.Errorf("registering %s: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.ifaceTables[name] = true
	s.mu.Unlock()
	return name, nil
}

// WriteInterfaceSamples records interface counter samples, each in the minute and hour
// bucket the middle of its interval falls in (series.Writer).
func (s *Store) WriteInterfaceSamples(ctx context.Context, samples []series.InterfaceSample) error {
	s.file.Lock()
	defer s.file.Unlock()
	if len(samples) == 0 {
		return nil
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// The tables are made first, outside the transaction that fills both granularities:
	// a write that fails leaves neither the minutes nor the hours behind.
	type batch struct {
		name string
		rows []series.InterfaceSample
		g    flowdata.Granularity
	}
	var batches []*batch
	for _, g := range []flowdata.Granularity{flowdata.Minute, flowdata.Hour} {
		byTable := map[string]*batch{}
		for _, smp := range samples {
			name, err := s.ensureIfaceTable(ctx, g, g.Period(sampleBucket(smp, g)))
			if err != nil {
				return err
			}
			if byTable[name] == nil {
				byTable[name] = &batch{name: name, g: g}
				batches = append(batches, byTable[name])
			}
			byTable[name].rows = append(byTable[name].rows, smp)
		}
	}
	if _, err := conn.ExecContext(ctx, `BEGIN TRANSACTION`); err != nil {
		return err
	}
	err = conn.Raw(func(dc any) error {
		for _, b := range batches {
			app, err := duckdb.NewAppenderFromConn(duckfile.Native(dc), "", b.name)
			if err != nil {
				return fmt.Errorf("appender for %s: %w", b.name, err)
			}
			for _, smp := range b.rows {
				if err := app.AppendRow(sampleBucket(smp, b.g), smp.Source, smp.IfIndex, smp.InOctets, smp.OutOctets,
					smp.InPackets, smp.OutPackets, smp.InErrors, smp.OutErrors, smp.InDiscards, smp.OutDiscards, smp.Seconds); err != nil {
					_ = app.Close()
					return fmt.Errorf("appending to %s: %w", b.name, err)
				}
			}
			if err := app.Close(); err != nil {
				return fmt.Errorf("flushing %s: %w", b.name, err)
			}
		}
		return nil
	})
	if err != nil {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`)
		return err
	}
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), `COMMIT`); err != nil {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`)
		return err
	}
	s.mu.Lock()
	for _, b := range batches {
		s.dirty[b.name] = true
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) compactIfaceTable(ctx context.Context, name string) error {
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
		`CREATE TABLE ` + tmp + ` ` + ifaceColumns,
		`INSERT INTO ` + tmp + ` SELECT ` + ifaceKeyColumns + `, ` + ifaceSums + ` FROM ` + name + ` GROUP BY ` + ifaceKeyColumns,
		`DROP TABLE ` + name,
		`ALTER TABLE ` + tmp + ` RENAME TO ` + name,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("compacting %s: %w", name, err)
		}
	}
	return tx.Commit()
}

// InterfaceSeries returns an interface's counters over [from, to), and how wide the buckets
// are: a minute for ranges under a day, an hour otherwise or where the minutes are gone
// (flowdata.CounterGranularity). Buckets without samples are left out.
func (s *Store) InterfaceSeries(ctx context.Context, source string, ifIndex uint32, from, to time.Time) ([]flowdata.InterfacePoint, time.Duration, error) {
	if !to.After(from) || to.Sub(from) > flowdata.MaxRange {
		return nil, 0, flowdata.ErrInvalidRange
	}
	g, err := flowdata.CounterGranularity(ctx, s, from, to)
	if err != nil {
		return nil, 0, err
	}
	s.mu.Lock()
	var parts []string
	for name := range s.ifaceTables {
		if tg, p, ok := parseIfaceTable(name); ok && tg == g && p.Before(to) && g.PeriodEnd(p).After(from) {
			parts = append(parts, `SELECT * FROM `+name)
		}
	}
	s.mu.Unlock()
	out := []flowdata.InterfacePoint{}
	if len(parts) == 0 {
		return out, g.Bucket(), nil
	}
	sort.Strings(parts)
	rows, err := s.db.QueryContext(ctx, `SELECT bucket, sum(in_octets), sum(out_octets), sum(in_errors + out_errors), sum(in_discards + out_discards), sum(seconds)
		FROM (`+strings.Join(parts, ` UNION ALL `)+`) WHERE source = ? AND if_index = ? AND bucket >= ? AND bucket < ?
		GROUP BY bucket ORDER BY bucket`, source, ifIndex, from.UTC().Truncate(g.Bucket()), to.UTC())
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var p flowdata.InterfacePoint
		var in, outB float64
		var secs float64
		if err := rows.Scan(&p.T, &in, &outB, &p.Errors, &p.Discards, &secs); err != nil {
			return nil, 0, err
		}
		p.T = p.T.UTC()
		p.InOctets, p.OutOctets = in, outB
		if secs > 0 {
			p.InBps, p.OutBps = in*8/secs, outB*8/secs
		}
		p.Coverage = min(secs/g.Bucket().Seconds(), 1)
		out = append(out, p)
	}
	return out, g.Bucket(), rows.Err()
}

// completeHour is how many seconds of an hour polling must cover for Reconciliation to
// trust it: all but a missed poll or so.
const completeHour = 59 * 60

// ReconciliationHours returns an interface's hours in [from, to), oldest first: from the
// hour Interface Counters of source, and for hours they don't have, from snmp_hours,
// which Exporters' own SNMP polling kept before SNMP moved onto Data Sources.
func (s *Store) ReconciliationHours(ctx context.Context, source string, exporter netip.Addr, ifName string, ifIndexes []uint32, from, to time.Time) ([]flowdata.SNMPHour, error) {
	byHour := map[time.Time]flowdata.SNMPHour{}
	if source != "" && len(ifIndexes) > 0 {
		s.mu.Lock()
		var parts []string
		for name := range s.ifaceTables {
			if g, p, ok := parseIfaceTable(name); ok && g == flowdata.Hour && p.Before(to) && flowdata.Hour.PeriodEnd(p).After(from) {
				parts = append(parts, `SELECT * FROM `+name)
			}
		}
		s.mu.Unlock()
		if len(parts) > 0 {
			sort.Strings(parts)
			rows, err := s.db.QueryContext(ctx, `SELECT bucket, sum(in_octets), sum(out_octets), sum(in_packets), sum(out_packets), sum(seconds)
				FROM (`+strings.Join(parts, ` UNION ALL `)+`) c
				WHERE c.source = ? AND c.if_index IN `+indexList(ifIndexes)+` AND bucket >= ? AND bucket < ? GROUP BY bucket`, source, from.UTC(), to.UTC())
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var h flowdata.SNMPHour
				var secs float64
				if err := rows.Scan(&h.Hour, &h.InOctets, &h.OutOctets, &h.InPackets, &h.OutPackets, &secs); err != nil {
					rows.Close()
					return nil, err
				}
				h.Hour, h.Complete = h.Hour.UTC(), secs >= completeHour
				byHour[h.Hour] = h
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
	}
	old, err := s.SNMPHours(ctx, exporter, ifName, from, to)
	if err != nil {
		return nil, err
	}
	for _, h := range old {
		if _, ok := byHour[h.Hour]; !ok {
			byHour[h.Hour] = h
		}
	}
	out := make([]flowdata.SNMPHour, 0, len(byHour))
	for _, h := range byHour {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hour.Before(out[j].Hour) })
	return out, nil
}

// InterfacesNow returns each interface of source with counters in the hour before now:
// its latest minute's rates and the hour's errors and discards.
func (s *Store) InterfacesNow(ctx context.Context, source string, now time.Time) (map[uint32]flowdata.InterfaceNow, error) {
	from := now.Add(-time.Hour).UTC()
	s.mu.Lock()
	var parts []string
	for name := range s.ifaceTables {
		if g, p, ok := parseIfaceTable(name); ok && g == flowdata.Minute && p.Before(now) && flowdata.Minute.PeriodEnd(p).After(from) {
			parts = append(parts, `SELECT * FROM `+name)
		}
	}
	s.mu.Unlock()
	out := map[uint32]flowdata.InterfaceNow{}
	if len(parts) == 0 {
		return out, nil
	}
	sort.Strings(parts)
	rows, err := s.db.QueryContext(ctx, `WITH m AS (SELECT if_index, bucket, sum(in_octets) AS i, sum(out_octets) AS o, sum(seconds) AS secs,
			sum(in_errors + out_errors) AS e, sum(in_discards + out_discards) AS d
		FROM (`+strings.Join(parts, ` UNION ALL `)+`) WHERE source = ? AND bucket >= ? GROUP BY if_index, bucket)
		SELECT if_index, max(bucket), arg_max(i * 8 / secs, bucket), arg_max(o * 8 / secs, bucket), sum(e), sum(d)
		FROM m WHERE secs > 0 GROUP BY if_index`, source, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n flowdata.InterfaceNow
		if err := rows.Scan(&n.IfIndex, &n.At, &n.InBps, &n.OutBps, &n.HourErrors, &n.HourDiscards); err != nil {
			return nil, err
		}
		n.At = n.At.UTC()
		out[n.IfIndex] = n
	}
	return out, rows.Err()
}

// InterfacePeaks returns, per step bucket in [from, to), the highest one-minute rate of
// the sum of ifaces, in and out apart. It reads minute counters only, so buckets past
// minute retention are absent. A minute's rate per interface is its octets over the
// seconds polling covered; minutes without coverage count for nothing.
func (s *Store) InterfacePeaks(ctx context.Context, ifaces []flowdata.InterfaceRef, from, to time.Time, step time.Duration) ([]flowdata.InterfacePeak, error) {
	if !to.After(from) || to.Sub(from) > flowdata.MaxRange || step <= flowdata.Minute.Bucket() {
		return nil, flowdata.ErrInvalidRange
	}
	// The first step bucket starts before from, and counts its minutes from there.
	first := from.UTC().Truncate(step)
	s.mu.Lock()
	var parts []string
	for name := range s.ifaceTables {
		if tg, p, ok := parseIfaceTable(name); ok && tg == flowdata.Minute && p.Before(to) && flowdata.Minute.PeriodEnd(p).After(first) {
			parts = append(parts, `SELECT * FROM `+name)
		}
	}
	s.mu.Unlock()
	out := []flowdata.InterfacePeak{}
	if len(parts) == 0 || len(ifaces) == 0 {
		return out, nil
	}
	sort.Strings(parts)
	args := make([]any, 0, 2*len(ifaces)+3)
	pairs := make([]string, len(ifaces))
	for i, r := range ifaces {
		pairs[i] = `(?, ?)`
		args = append(args, r.Source, r.IfIndex)
	}
	args = append(args, first, to.UTC(), int64(step/time.Second))
	rows, err := s.db.QueryContext(ctx, `WITH m AS (
			SELECT bucket, sum(in_octets) AS i, sum(out_octets) AS o, sum(seconds) AS secs
			FROM (`+strings.Join(parts, ` UNION ALL `)+`) WHERE (source, if_index) IN (`+strings.Join(pairs, `, `)+`) AND bucket >= ? AND bucket < ?
			GROUP BY bucket, source, if_index HAVING sum(seconds) > 0),
		per AS (SELECT bucket, sum(i * 8 / secs) AS in_bps, sum(o * 8 / secs) AS out_bps FROM m GROUP BY bucket)
		SELECT time_bucket(to_seconds(?), bucket) AS b, max(in_bps), max(out_bps) FROM per GROUP BY b ORDER BY b`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p flowdata.InterfacePeak
		if err := rows.Scan(&p.T, &p.InBps, &p.OutBps); err != nil {
			return nil, err
		}
		p.T = p.T.UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// sampleBucket is the bucket a sample's traffic mostly happened in: the middle of its
// interval, not the end of the poll. Flow Rollups file bytes by when they happened, so
// a poll ending at 12:01:05 belongs with the Flows of 12:00, not 12:01.
func sampleBucket(smp series.InterfaceSample, g flowdata.Granularity) time.Time {
	mid := smp.At.Add(-time.Duration(smp.Seconds * float64(time.Second) / 2))
	return mid.UTC().Truncate(g.Bucket())
}
