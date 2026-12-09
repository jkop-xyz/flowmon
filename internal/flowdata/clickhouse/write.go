package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// Write appends Flows and their Rollup contributions: one insert of raw Flows, then one of
// minute and one of hour Rollup rows, however many days the batch spans. ClickHouse has no
// transaction across them, so a failure between them leaves raw Flows without their
// Rollups, which Reprocess rebuilds. Like the ingest path, it never inserts per Flow.
func (s *Store) Write(ctx context.Context, flows []flow.Flow) error {
	if len(flows) == 0 {
		return nil
	}
	if err := s.owned(); err != nil {
		return err
	}
	raw := specByTable[flowdata.TableFlows]
	// The Rollup rows are worked out while the raw Flows are on their way: the client side
	// of a batch is a third of its time. They are inserted only after the raw Flows are in.
	type rollupRows struct {
		sp   *spec
		rows []flowdata.Row
		days map[string]bool
	}
	var wg sync.WaitGroup
	var rolled [2]rollupRows
	for i, g := range []flowdata.Granularity{flowdata.Minute, flowdata.Hour} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rolled[i].sp = specByTable[rollupTable(g)]
			rolled[i].rows, rolled[i].days = rollupRowsOf(g, flows, time.Time{})
		}()
	}
	rows := make([]flowdata.Row, len(flows))
	for i := range flows {
		rows[i] = flowdata.FlowRow(&flows[i])
	}
	err := s.insert(ctx, s.table(raw), raw, rows)
	wg.Wait()
	if err != nil {
		return err
	}
	for _, r := range rolled {
		if err := s.insertRollups(ctx, r.sp, r.rows, r.days); err != nil {
			return err
		}
	}
	s.markTopDirty(remoteSpans(flows))
	return s.saveASNNames(ctx, flows)
}

func rollupTable(g flowdata.Granularity) flowdata.Table {
	if g == flowdata.Hour {
		return flowdata.TableRollupHour
	}
	return flowdata.TableRollupMinute
}

// rollupRowsOf is the Rollup rows flows contribute at g, pre-aggregated per batch: the same
// key appears in many batches, and the table sums partial rows. Contributions to buckets
// before minBucket are skipped. days are the partitions the rows fall in.
func rollupRowsOf(g flowdata.Granularity, flows []flow.Flow, minBucket time.Time) ([]flowdata.Row, map[string]bool) {
	var rs []rollup.Row
	for i := range flows {
		for _, r := range rollup.Contributions(&flows[i], g.Bucket()) {
			if !r.Key.Bucket.Before(minBucket) {
				rs = append(rs, r)
			}
		}
	}
	agg := rollup.Aggregate(rs)
	rows := make([]flowdata.Row, 0, len(agg))
	days := map[string]bool{}
	for k, m := range agg {
		rows = append(rows, flowdata.Row{k.Bucket, k.Exporter, k.LocalHost, k.LocalIsExporterHost, uint8(k.PeerKind), k.PeerLocalHost,
			k.PeerASN, k.PeerCountry, k.Protocol, k.ServicePort, m.BytesRx, m.BytesTx, m.PacketsRx, m.PacketsTx, m.Flows,
			m.EstimatedRx, m.EstimatedTx, k.LocalMAC})
		days[partitionID(k.Bucket)] = true
	}
	return rows, days
}

func (s *Store) insertRollups(ctx context.Context, sp *spec, rows []flowdata.Row, days map[string]bool) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.insert(ctx, s.table(sp), sp, rows); err != nil {
		return err
	}
	for id := range days {
		s.markDirty(sp, id)
	}
	return nil
}

// rollupSpan is the time range a Flow's bytes are spread over.
type rollupSpan struct{ start, end time.Time }

// remoteSpans returns the time each Flow with a Remote IP is spread over.
func remoteSpans(flows []flow.Flow) []rollupSpan {
	var out []rollupSpan
	for i := range flows {
		f := &flows[i]
		if f.Direction != flow.DirectionInbound && f.Direction != flow.DirectionOutbound {
			continue
		}
		start, end := f.Start.UTC(), f.End.UTC()
		if d := end.Sub(start); d <= 0 || d > rollup.MaxSpread {
			start = end
		}
		out = append(out, rollupSpan{start, end})
	}
	return out
}

func (s *Store) loadASNNames(ctx context.Context) error {
	rows, err := s.write.Query(ctx, `SELECT asn, argMax(name, updated) FROM `+s.qual(tblASN)+` GROUP BY asn`)
	if err != nil {
		return fmt.Errorf("loading ASN names: %w", err)
	}
	defer rows.Close()
	names := map[uint32]string{}
	for rows.Next() {
		var asn uint32
		var name string
		if err := rows.Scan(&asn, &name); err != nil {
			return err
		}
		names[asn] = name
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.asns = names
	s.mu.Unlock()
	return nil
}

// saveASNNames records ASN Owner names that are new or changed: one per ASN, latest wins.
func (s *Store) saveASNNames(ctx context.Context, flows []flow.Flow) error {
	changed := map[uint32]string{}
	s.mu.Lock()
	for i := range flows {
		f := &flows[i]
		if f.PeerASN != 0 && f.PeerASNOrg != "" && s.asns[f.PeerASN] != f.PeerASNOrg {
			changed[f.PeerASN] = f.PeerASNOrg
		}
	}
	s.mu.Unlock()
	if len(changed) == 0 {
		return nil
	}
	b, err := s.write.PrepareBatch(ctx, `INSERT INTO `+s.qual(tblASN)+` (asn, name, updated)`)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for asn, name := range changed {
		if err := b.Append(asn, name, now); err != nil {
			_ = b.Abort()
			return err
		}
	}
	if err := b.Send(); err != nil {
		return fmt.Errorf("saving ASN names: %w", err)
	}
	s.mu.Lock()
	for asn, name := range changed {
		s.asns[asn] = name
	}
	s.mu.Unlock()
	return nil
}

// ASNName returns the stored ASN Owner name for asn, or "".
func (s *Store) ASNName(asn uint32) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asns[asn]
}

// WriteDNS appends DNS Queries.
func (s *Store) WriteDNS(ctx context.Context, qs []flowdata.DNSQuery) error {
	if len(qs) == 0 {
		return nil
	}
	if err := s.owned(); err != nil {
		return err
	}
	sp := specByTable[flowdata.TableDNS]
	rows := make([]flowdata.Row, len(qs))
	for i := range qs {
		q := &qs[i]
		answers := make([]string, len(q.Answers))
		for j, a := range q.Answers {
			answers[j] = a.String()
		}
		rows[i] = flowdata.Row{q.Time.UTC(), q.Source, q.Client.String(), q.ClientName, q.Name, q.Registrable, q.Type, q.Status, answers,
			q.CNAMEs, q.Blocked, q.Reason, q.Rule, q.Upstream, float64(q.Elapsed) / float64(time.Millisecond), q.Cached, q.Protocol}
	}
	return s.insert(ctx, s.table(sp), sp, rows)
}

// sampleBucket is the bucket a sample's traffic mostly happened in: the middle of its
// interval, not the end of the poll.
func sampleBucket(smp series.InterfaceSample, g flowdata.Granularity) time.Time {
	mid := smp.At.Add(-time.Duration(smp.Seconds * float64(time.Second) / 2))
	return mid.UTC().Truncate(g.Bucket())
}

// WriteInterfaceSamples records interface counter samples, each in the minute and hour
// bucket the middle of its interval falls in.
func (s *Store) WriteInterfaceSamples(ctx context.Context, samples []series.InterfaceSample) error {
	if len(samples) == 0 {
		return nil
	}
	if err := s.owned(); err != nil {
		return err
	}
	for _, g := range []flowdata.Granularity{flowdata.Minute, flowdata.Hour} {
		t := flowdata.TableIfaceMinute
		if g == flowdata.Hour {
			t = flowdata.TableIfaceHour
		}
		sp := specByTable[t]
		rows := make([]flowdata.Row, len(samples))
		days := map[string]bool{}
		for i, smp := range samples {
			b := sampleBucket(smp, g)
			rows[i] = flowdata.Row{b, smp.Source, smp.IfIndex, smp.InOctets, smp.OutOctets, smp.InPackets, smp.OutPackets,
				smp.InErrors, smp.OutErrors, smp.InDiscards, smp.OutDiscards, smp.Seconds}
			days[partitionID(b)] = true
		}
		if err := s.insert(ctx, s.table(sp), sp, rows); err != nil {
			return err
		}
		for id := range days {
			s.markDirty(sp, id)
		}
	}
	return nil
}

// WriteHealth records a poll's readings in its minute and hour. A second poll in the same
// minute (polls drift) is dropped, so the minute and the hour's mean count it once.
func (s *Store) WriteHealth(ctx context.Context, h series.Health) error {
	if len(h.Metrics) == 0 {
		return nil
	}
	if err := s.owned(); err != nil {
		return err
	}
	minute, hour := h.At.UTC().Truncate(time.Minute), h.At.UTC().Truncate(time.Hour)
	minSp, hourSp := specByTable[flowdata.TableHealthMinute], specByTable[flowdata.TableHealthHour]
	var already uint64
	if err := s.write.QueryRow(ctx, `SELECT count() FROM `+s.table(minSp)+` WHERE _partition_id = ? AND bucket = fromUnixTimestamp64Micro(toInt64(?), 'UTC') AND source = ?`,
		partitionID(minute), minute.UnixMicro(), h.Source).Scan(&already); err != nil {
		return err
	}
	if already > 0 {
		return nil
	}
	names := make([]string, 0, len(h.Metrics))
	for n := range h.Metrics {
		names = append(names, n)
	}
	sort.Strings(names)
	var mins, hours []flowdata.Row
	for _, n := range names {
		v := h.Metrics[n]
		mins = append(mins, flowdata.Row{minute, h.Source, n, v})
		hours = append(hours, flowdata.Row{hour, h.Source, n, v, uint32(1), v, v})
	}
	if err := s.insert(ctx, s.table(minSp), minSp, mins); err != nil {
		return fmt.Errorf("saving health: %w", err)
	}
	if err := s.insert(ctx, s.table(hourSp), hourSp, hours); err != nil {
		return fmt.Errorf("saving health: %w", err)
	}
	s.markDirty(hourSp, partitionID(hour))
	return nil
}

// AddSNMPDelta adds counter deltas to an interface's hour. complete=false marks the hour
// incomplete for good: partial rows sum, and the table keeps the least complete.
func (s *Store) AddSNMPDelta(ctx context.Context, exporter netip.Addr, ifName string, d flowdata.SNMPHour) error {
	if err := s.owned(); err != nil {
		return err
	}
	sp := specByTable[flowdata.TableSNMPHour]
	hour := d.Hour.UTC().Truncate(time.Hour)
	if err := s.insert(ctx, s.table(sp), sp, []flowdata.Row{{exporter.String(), ifName, hour, d.InOctets, d.OutOctets, d.InPackets, d.OutPackets, d.Complete}}); err != nil {
		return err
	}
	s.markDirty(sp, partitionID(hour))
	return nil
}

// importSNMPHours adds hours to snmp_hours. An hour the engine already has is replaced by
// the imported one: it comes from the engine being moved from, which counted the whole
// hour, while this one may have counted only the end of it.
func (s *Store) importSNMPHours(ctx context.Context, sp *spec, rows flowdata.Rows) error {
	return rows(func(batch []flowdata.Row) error {
		for _, r := range batch {
			if len(r) != len(sp.cols) {
				return fmt.Errorf("importing SNMP hours: %d values", len(r))
			}
			hour, _ := r[2].(time.Time)
			if err := s.write.Exec(ctx, `DELETE FROM `+s.table(sp)+` WHERE exporter = ? AND if_name = ? AND hour = fromUnixTimestamp64Micro(toInt64(?), 'UTC')`,
				r[0], r[1], hour.UTC().UnixMicro()); err != nil {
				return fmt.Errorf("importing SNMP hours: %w", err)
			}
		}
		if len(batch) == 0 {
			return nil
		}
		if err := s.insert(ctx, s.table(sp), sp, batch); err != nil {
			return err
		}
		for _, r := range batch {
			s.markDirty(sp, partitionID(r[2].(time.Time)))
		}
		return nil
	})
}

// RecordSeen adds obs: a new row, or an earlier first or later last time on one that
// exists. The table keeps the earliest first and latest last time of each key.
func (s *Store) RecordSeen(ctx context.Context, obs []flowdata.Seen) error {
	if len(obs) == 0 {
		return nil
	}
	if err := s.owned(); err != nil {
		return err
	}
	b, err := s.write.PrepareBatch(ctx, `INSERT INTO `+s.qual(tblSeen)+` (mac, dimension, value, first_seen, last_seen)`)
	if err != nil {
		return err
	}
	for _, o := range obs {
		if err := b.Append(o.MAC, string(o.Dimension), o.Value, o.FirstSeen.UTC(), o.LastSeen.UTC()); err != nil {
			_ = b.Abort()
			return err
		}
	}
	return b.Send()
}
