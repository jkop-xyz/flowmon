package clickhouse

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
	"github.com/jkop-xyz/flowmon/internal/series"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// Write appends Flows and their Rollup contributions: one insert of raw Flows, then one of
// minute and one of hour Rollup rows, however many days the batch spans. ClickHouse has no
// transaction across them. Each insert carries a deduplication token naming this batch and
// the table, and a failed insert is tried again (flowdata.KeepTrying), so a lost answer or
// a server that is away between the inserts doesn't count anything twice or leave the batch
// half written. What remains is an insert that is given up, or this process ending, between
// two inserts, which leaves raw Flows without all their Rollups; Reprocess rebuilds them.
// The days the batch touches are held shared until it is done, however long that takes, so
// a rewrite of one of them never sees half a batch. Like the ingest path, it never inserts per Flow.
func (s *Store) Write(ctx context.Context, flows []flow.Flow) error {
	if len(flows) == 0 {
		return nil
	}
	raw := specByTable[flowdata.TableFlows]
	// The Rollup rows are worked out while the raw rows are encoded: the client side of a
	// batch is a third of its time.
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
	rawDays := map[string]bool{}
	for i := range flows {
		rows[i] = flowdata.FlowRow(&flows[i])
		rawDays[partitionID(flows[i].End)] = true
	}
	wg.Wait()
	keys := ids(raw.name, rawDays)
	for _, r := range rolled {
		keys = append(keys, ids(r.sp.name, r.days)...)
	}
	unlock, err := s.lockShared(ctx, keys)
	if err != nil {
		return err
	}
	defer unlock()
	batch := newBatchID()
	err = s.keepTrying(ctx, func(ctx context.Context) error {
		return s.insertToken(ctx, s.table(raw), raw, rows, batch+"/"+raw.name)
	})
	if err != nil {
		return err
	}
	for i := range rows {
		s.arrivals.Wrote(dayKey{raw.name, partitionID(flows[i].End)}, rows[i])
	}
	// The raw Flows are stored, whatever becomes of their Rollups. A Reprocess that has done
	// their raw day adds them to the Rollup days it hasn't swapped in; those days are held
	// until this returns, so it can't swap one that has half of the batch.
	s.arrivals.Landed(flows)
	s.markTopDirty(remoteSpans(flows))
	for _, r := range rolled {
		err := s.keepTrying(ctx, func(ctx context.Context) error {
			return s.insertRollups(ctx, r.sp, r.rows, r.days, batch+"/"+r.sp.name)
		})
		if err != nil {
			return err
		}
		for _, row := range r.rows {
			s.arrivals.Wrote(dayKey{r.sp.name, partitionID(row[0].(time.Time))}, row)
		}
	}
	// The Flows are stored. A name that isn't is saved with the next Flow of its ASN.
	nctx, cancel := context.WithTimeout(ctx, flowdata.WriteTimeout)
	defer cancel()
	if err := s.saveASNNames(nctx, flows); err != nil {
		slog.Warn("saving ASN names", "err", err)
	}
	return nil
}

// keepTrying is flowdata.KeepTrying with a time limit on each try. Rows that can't be encoded
// are refused before anything is sent. An answer of the server is never taken as its final
// word on the rows: most of its errors pass, and those that don't, such as a missing table,
// fail the next batches as well. Another Flowmon that owns the database now is final.
func (s *Store) keepTrying(ctx context.Context, try func(context.Context) error) error {
	trouble := func(err error) flowdata.Trouble {
		var bad errBadRow
		if errors.As(err, &bad) || errors.Is(err, ErrLostOwnership) {
			return flowdata.Refused
		}
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if s.write.Ping(pctx) != nil {
			return flowdata.Away
		}
		return flowdata.Busy
	}
	return flowdata.KeepTrying(ctx, trouble, func() error {
		if err := s.owned(); err != nil {
			return err
		}
		tctx, cancel := context.WithTimeout(ctx, flowdata.WriteTimeout)
		defer cancel()
		return try(tctx)
	})
}

// newBatchID names one Write call, for the deduplication tokens of its inserts.
func newBatchID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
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

func (s *Store) insertRollups(ctx context.Context, sp *spec, rows []flowdata.Row, days map[string]bool, token string) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.insertToken(ctx, s.table(sp), sp, rows, token); err != nil {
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
	dnsDays := map[string]bool{}
	for i := range qs {
		dnsDays[partitionID(qs[i].Time)] = true
	}
	unlock, err := s.lockShared(ctx, ids(sp.name, dnsDays))
	if err != nil {
		return err
	}
	defer unlock()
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
	token := samplesToken(samples)
	for _, g := range []flowdata.Granularity{flowdata.Hour, flowdata.Minute} {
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
		unlock, err := s.lockShared(ctx, ids(sp.name, days))
		if err != nil {
			return err
		}
		// The token names these samples and this table: sending the same samples again, as
		// a caller does after a failure, adds only the half that is missing.
		err = s.insertToken(ctx, s.table(sp), sp, rows, token+"/"+sp.name)
		unlock()
		if err != nil {
			return err
		}
		for id := range days {
			s.markDirty(sp, id)
		}
	}
	return nil
}

// samplesToken names a batch of samples by what identifies each: its source, interface
// and time.
func samplesToken(samples []series.InterfaceSample) string {
	h := sha256.New()
	for _, smp := range samples {
		fmt.Fprintf(h, "%s/%d/%d/%v\n", smp.Source, smp.IfIndex, smp.At.UnixMicro(), smp.Seconds)
	}
	return "iface/" + hex.EncodeToString(h.Sum(nil)[:16])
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
	unlock, err := s.lockShared(ctx, []dayKey{{minSp.name, partitionID(minute)}, {hourSp.name, partitionID(hour)}})
	if err != nil {
		return err
	}
	defer unlock()
	// The hour goes first and the minute last, so a minute that is there means its hour is
	// too. A poll whose minute never landed is written again, and the token drops the
	// half that did.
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
	token := fmt.Sprintf("health/%s/%d", h.Source, minute.UnixMicro())
	if err := s.insertToken(ctx, s.table(hourSp), hourSp, hours, token+"/"+hourSp.name); err != nil {
		return fmt.Errorf("saving health: %w", err)
	}
	if err := s.insertToken(ctx, s.table(minSp), minSp, mins, token+"/"+minSp.name); err != nil {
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
	unlock, err := s.lockShared(ctx, []dayKey{{sp.name, partitionID(hour)}})
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.insert(ctx, s.table(sp), sp, []flowdata.Row{{exporter.String(), ifName, hour, d.InOctets, d.OutOctets, d.InPackets, d.OutPackets, d.Complete}}); err != nil {
		return err
	}
	s.markDirty(sp, partitionID(hour))
	return nil
}

// importSNMPHours adds hours to snmp_hours. An hour the engine already has is replaced by
// the imported one: it comes from the engine being moved from, which counted the whole
// hour, while this one may have counted only the end of it.
// snmpChunk is how many hours one DELETE of an import names.
const snmpChunk = 500

func (s *Store) importSNMPHours(ctx context.Context, sp *spec, rows flowdata.Rows) error {
	return rows(func(batch []flowdata.Row) error {
		for len(batch) > 0 {
			n := min(len(batch), snmpChunk)
			if err := s.importSNMPChunk(ctx, sp, batch[:n]); err != nil {
				return err
			}
			batch = batch[n:]
		}
		return nil
	})
}

func (s *Store) importSNMPChunk(ctx context.Context, sp *spec, batch []flowdata.Row) error {
	days := map[string]bool{}
	for _, r := range batch {
		if len(r) != len(sp.cols) {
			return fmt.Errorf("importing SNMP hours: %d values", len(r))
		}
		hour, ok := r[2].(time.Time)
		if !ok {
			return fmt.Errorf("importing SNMP hours: %T is not a time", r[2])
		}
		days[partitionID(hour)] = true
	}
	unlock, err := s.lockShared(ctx, ids(sp.name, days))
	if err != nil {
		return err
	}
	defer unlock()
	// The hours the engine already has are replaced: one DELETE for the batch, and none at
	// all when none of the batch's days has rows yet.
	have, err := s.partitions(ctx, sp.name)
	if err != nil {
		return err
	}
	anyHave := false
	for _, id := range have {
		anyHave = anyHave || days[id]
	}
	if anyHave {
		var where []string
		var args []any
		for _, r := range batch {
			where = append(where, `(exporter = ? AND if_name = ? AND hour = fromUnixTimestamp64Micro(?, 'UTC'))`)
			args = append(args, r[0], r[1], r[2].(time.Time).UTC().UnixMicro())
		}
		if err := s.long.Exec(ctx, chconn.Delete, `DELETE FROM `+s.table(sp)+` WHERE `+strings.Join(where, ` OR `), args...); err != nil {
			return fmt.Errorf("importing SNMP hours: %w", err)
		}
	}
	if err := s.insert(ctx, s.table(sp), sp, batch); err != nil {
		return err
	}
	for id := range days {
		s.markDirty(sp, id)
	}
	return nil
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
