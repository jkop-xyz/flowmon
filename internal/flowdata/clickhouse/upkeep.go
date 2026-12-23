package clickhouse

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/netip"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// compactQuiet is how long a partition must have gone without a write before Compact asks
// the server to merge it. A variable so tests can shorten it.
var compactQuiet = 10 * time.Minute

// Compact asks the server to merge the partial rows each write batch appends, in the
// partitions that have been quiet for compactQuiet. The server merges them in the
// background as well, and reads sum partial rows, so Compact only saves space and reading
// time. A partition still being written is left to the server: an OPTIMIZE merges the
// whole partition however it is asked, which took 3 to 11 s for up to 16M rows on a busy day
// each time it ran (ADR 0010). It is a plain OPTIMIZE, never FINAL.
func (s *Store) Compact(ctx context.Context) error {
	s.mu.Lock()
	var keys []dirtyKey
	for k, at := range s.dirty {
		if time.Since(at) >= compactQuiet {
			keys = append(keys, k)
			delete(s.dirty, k)
		}
	}
	s.mu.Unlock()
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].table != keys[j].table {
			return keys[i].table < keys[j].table
		}
		return keys[i].id < keys[j].id
	})
	for i, k := range keys {
		if !partitionIDPattern.MatchString(k.id) {
			continue
		}
		if err := s.long.Exec(ctx, chconn.Merge, `OPTIMIZE TABLE `+s.qual(k.table)+` PARTITION ID '`+k.id+`'`); err != nil {
			s.mu.Lock()
			for _, r := range keys[i:] {
				s.dirty[r] = time.Now() // try again next time
			}
			s.mu.Unlock()
			return fmt.Errorf("compacting %s: %w", k.table, err)
		}
	}
	return nil
}

// Top Remote IPs (ADR 0004). A period is built from raw Flows once its Watermark has
// passed, and built again if late Flows or reprocessing change it afterwards. A build
// makes the period's day partition in the staging table and swaps it in, so readers see
// the old list or the new one.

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

func topTable(gran string) flowdata.Table {
	if gran == "day" {
		return flowdata.TableTopRemoteDay
	}
	return flowdata.TableTopRemoteHour
}

func (s *Store) loadTopRemoteBuilt(ctx context.Context) error {
	rows, err := s.write.Query(ctx, `SELECT granularity, period, max(built_at) FROM `+s.qual(tblBuilt)+` GROUP BY granularity, period`)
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
// so they are built again. Writes mark them as they happen, but only in memory: a restart
// before the next build would otherwise keep those lists short for good.
func (s *Store) markLateTopDirty(ctx context.Context, builtAt map[period]time.Time) error {
	if len(builtAt) == 0 {
		return nil
	}
	// Flows collapse to (first hour, last hour, newest arrival): a handful of rows.
	rows, err := s.long.Query(ctx, chconn.Build, `SELECT toStartOfHour(start_ts), toStartOfHour(end_ts), max(received) FROM `+s.qual("flows")+`
		WHERE direction IN (1, 2) GROUP BY 1, 2`)
	if err != nil {
		return fmt.Errorf("checking for late Flows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h0, h1, received time.Time
		if err := rows.Scan(&h0, &h1, &received); err != nil {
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
	return rows.Err()
}

func micro(t time.Time) string {
	return fmt.Sprintf("fromUnixTimestamp64Micro(%d, 'UTC')", t.UTC().UnixMicro())
}

// topRemoteSQL selects the Top Remote IPs rows of period p from raw Flows: per Flow its
// share of bytes and packets inside the period, spread over its duration like Rollups are,
// kept for the TopRemoteKeep Remote IPs of each Local Host by bytes and by Flow count, and
// the rest summed into one row with remote_ip ”.
func (s *Store) topRemoteSQL(p period) string {
	w0, w1 := p.start(), p.start().Add(periodSize(p.gran))
	m0, m1 := w0.UnixMicro(), w1.UnixMicro()
	spreadMicro := rollup.MaxSpread.Microseconds()
	dur := `(toUnixTimestamp64Micro(end_ts) - toUnixTimestamp64Micro(start_ts))`
	inWin := fmt.Sprintf(`(end_ts >= %s AND end_ts < %s)`, micro(w0), micro(w1))
	share := fmt.Sprintf(`if(%[1]s <= 0 OR %[1]s > %[2]d, if(%[3]s, 1.0, 0.0),
		toFloat64(least(toUnixTimestamp64Micro(end_ts), toInt64(%[4]d)) - greatest(toUnixTimestamp64Micro(start_ts), toInt64(%[5]d))) / %[1]s)`,
		dur, spreadMicro, inWin, m1, m0)
	return fmt.Sprintf(`WITH f AS (
	SELECT exporter, ifNull(local_host, '') AS lh, local_is_exporter_host AS leh, ifNull(peer, '') AS pr, peer_country AS pc, peer_asn AS pa,
		%[1]s AS sh, if(%[2]s, 1.0, 0.0) AS fl, direction AS dr, bytes AS b, packets AS pk, sampling_rate > 1 AS sampled
	FROM %[3]s
	WHERE direction IN (1, 2) AND end_ts >= %[4]s AND start_ts < %[5]s AND end_ts < %[6]s AND (sh > 0 OR fl > 0)),
g AS (
	SELECT exporter, lh, max(leh) AS leh, pr, max(pc) AS pc, max(pa) AS pa,
		sum(sh * if(dr = 1, b, 0)) AS rx, sum(sh * if(dr = 2, b, 0)) AS tx, sum(sh * if(dr = 1, pk, 0)) AS prx, sum(sh * if(dr = 2, pk, 0)) AS ptx,
		sum(fl) AS fl, sum(sh * if(dr = 1 AND sampled, b, 0)) AS erx, sum(sh * if(dr = 2 AND sampled, b, 0)) AS etx
	FROM f GROUP BY exporter, lh, pr),
r AS (
	SELECT *, row_number() OVER (PARTITION BY exporter, lh ORDER BY rx + tx DESC, pr) <= %[7]d
		OR row_number() OVER (PARTITION BY exporter, lh ORDER BY fl DESC, rx + tx DESC, pr) <= %[7]d AS keep
	FROM g),
k AS (
	SELECT *, if(keep, pr, '') AS rip, if(keep, pc, '') AS rpc, if(keep, pa, 0) AS rpa FROM r)
SELECT '%[8]s' AS granularity, %[9]s AS period, exporter, lh AS local_host, max(leh) AS local_is_exporter_host, rip AS remote_ip, rpc AS peer_country, rpa AS peer_asn,
	sum(rx), sum(tx), sum(prx), sum(ptx), sum(fl), sum(erx), sum(etx)
FROM k GROUP BY exporter, lh, rip, rpc, rpa`,
		share, inWin, s.qual("flows"), micro(w0), micro(w1), micro(w1.Add(rollup.MaxSpread)), flowdata.TopRemoteKeep, p.gran, micro(w0))
}

// buildTopRemote (re)builds one period from raw Flows.
func (s *Store) buildTopRemote(ctx context.Context, p period) error {
	if err := s.owned(); err != nil {
		return err
	}
	sp := specByTable[topTable(p.gran)]
	start := p.start()
	id := partitionID(start)
	unlock, err := s.lockDays(ctx, dayKey{sp.name, id})
	if err != nil {
		return err
	}
	defer unlock()
	done, err := s.stageMu.take(ctx)
	if err != nil {
		return err
	}
	defer done()
	stg, err := s.stage(ctx, sp.name)
	if err != nil {
		return err
	}
	defer s.dropStage(stg)
	// The day's other periods stay as they are.
	if err := s.long.Exec(ctx, chconn.Build, `INSERT INTO `+stg+` SELECT * FROM `+s.table(sp)+` WHERE _partition_id = ? AND period != `+micro(start), id); err != nil {
		return fmt.Errorf("building Top Remote IPs: %w", err)
	}
	if err := s.long.Exec(ctx, chconn.Build, `INSERT INTO `+stg+` (`+sp.colNames()+`) `+s.topRemoteSQL(p)); err != nil {
		return fmt.Errorf("building Top Remote IPs: %w", err)
	}
	if err := s.swapPartition(ctx, dayKey{sp.name, id}, sp.name, id, stg); err != nil {
		return err
	}
	if err := s.write.Exec(ctx, `INSERT INTO `+s.qual(tblBuilt)+` (granularity, period, built_at) SELECT ?, `+micro(start)+`, now64(6, 'UTC')`, p.gran); err != nil {
		return fmt.Errorf("building Top Remote IPs: %w", err)
	}
	s.mu.Lock()
	s.topBuilt[p] = true
	delete(s.topDirty, p)
	s.mu.Unlock()
	return nil
}

// BuildTopRemote builds every hour and day of Top Remote IPs that is complete (its end is
// more than watermark before now) and not built yet, or changed since. Only periods with
// raw Flows can be built. It returns how many periods were built.
func (s *Store) BuildTopRemote(ctx context.Context, now time.Time, watermark time.Duration) (int, error) {
	days, err := s.Days(ctx, flowdata.TableFlows)
	if err != nil || len(days) == 0 {
		return 0, err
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

// buildDayTopBeforeDrop builds a raw day's daily Top Remote IPs unless they are built and
// current: once its Flows are gone they can't be.
func (s *Store) buildDayTopBeforeDrop(ctx context.Context, day time.Time) error {
	p := period{"day", day.Unix()}
	s.mu.Lock()
	built := s.topBuilt[p] && !s.topDirty[p]
	s.mu.Unlock()
	if built {
		return nil
	}
	return s.buildTopRemote(ctx, p)
}

// forgetTopRemote forgets the build state of the periods of a dropped day of lists.
func (s *Store) forgetTopRemote(ctx context.Context, t flowdata.Table, day time.Time) error {
	gran := "hour"
	if t == flowdata.TableTopRemoteDay {
		gran = "day"
	}
	// Forgotten here first: the day is gone, and retention doesn't come back to it when the
	// delete fails or is given up on.
	s.mu.Lock()
	for per := range s.topBuilt {
		if per.gran == gran && !per.start().Before(day) && per.start().Before(day.Add(24*time.Hour)) {
			delete(s.topBuilt, per)
			delete(s.topDirty, per)
		}
	}
	s.mu.Unlock()
	if err := s.long.Exec(ctx, chconn.Prune, `DELETE FROM `+s.qual(tblBuilt)+` WHERE granularity = ? AND period >= `+micro(day)+` AND period < `+micro(day.Add(24*time.Hour)), gran); err != nil {
		return fmt.Errorf("Top Remote IPs retention: %w", err)
	}
	return nil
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

// Domain Rollups (ADR 0005) are built from raw Flows DomainRollupDelay after the Flows were
// received, so a built total never changes. Each Flow is counted once: by when it was
// received.

// domainBuildChunk bounds how much one build reads, after Flowmon was off for a while.
const domainBuildChunk = time.Hour

const (
	// keyDomainsBuilt is the marker that records how far Domain Rollups are built.
	keyDomainsBuilt = "domain_rollups_built"
	// keyDomainsBuilding is the marker that records the end of the chunk being counted, whose
	// start is keyDomainsBuilt. A chunk is stored in several inserts. If it is later than
	// keyDomainsBuilt, the last run ended between them, and the chunk is counted again with
	// the same bounds before anything else.
	keyDomainsBuilding = "domain_rollups_building"
)

// DomainRollupsBuilt returns how far Domain Rollups are built: every Flow received before
// it is counted. Zero until the first build.
func (s *Store) DomainRollupsBuilt(ctx context.Context) (time.Time, error) {
	return s.timeMarker(ctx, keyDomainsBuilt)
}

func (s *Store) timeMarker(ctx context.Context, key string) (time.Time, error) {
	v, ok, err := s.marker(ctx, key)
	if err != nil || !ok {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, v)
}

func (s *Store) setTimeMarker(ctx context.Context, key string, t time.Time) error {
	return s.setMarker(ctx, key, t.UTC().Format(time.RFC3339Nano))
}

// BuildDomainRollups counts the Flows received up to now minus DomainRollupDelay that
// aren't counted yet. The first build starts at that point. It returns how many Flows it
// counted.
func (s *Store) BuildDomainRollups(ctx context.Context, now time.Time) (int, error) {
	if err := s.owned(); err != nil {
		return 0, err
	}
	done, err := s.domainMu.take(ctx)
	if err != nil {
		return 0, err
	}
	defer done()
	through := now.Add(-flowdata.DomainRollupDelay).UTC().Truncate(time.Minute)
	built, total, err := s.finishDomainChunk(ctx)
	if err != nil {
		return total, err
	}
	if built.IsZero() {
		return 0, s.setTimeMarker(ctx, keyDomainsBuilt, through)
	}
	for built.Before(through) {
		end := built.Add(domainBuildChunk)
		if end.After(through) {
			end = through
		}
		// Known before the first row is in, so that a run after this one takes the same chunk.
		if err := s.setTimeMarker(ctx, keyDomainsBuilding, end); err != nil {
			return total, err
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

// SettleDomainRollups finishes a chunk that a build left half stored, and says whether there
// was one. A copy of half a chunk couldn't be finished: only this server knows which of its
// inserts it has.
func (s *Store) SettleDomainRollups(ctx context.Context) (bool, error) {
	done, err := s.domainMu.take(ctx)
	if err != nil {
		return false, err
	}
	defer done()
	before, err := s.DomainRollupsBuilt(ctx)
	if err != nil {
		return false, err
	}
	built, _, err := s.finishDomainChunk(ctx)
	return !built.Equal(before), err
}

// finishDomainChunk counts the chunk the last run began and didn't finish, if there is one.
// It returns how far Domain Rollups are built then, and how many Flows it counted. domainMu
// must be held.
func (s *Store) finishDomainChunk(ctx context.Context) (built time.Time, n int, err error) {
	if built, err = s.DomainRollupsBuilt(ctx); err != nil {
		return built, 0, err
	}
	end, err := s.timeMarker(ctx, keyDomainsBuilding)
	if err != nil || built.IsZero() || !end.After(built) {
		return built, 0, err
	}
	if n, err = s.buildDomainRollups(ctx, built, end); err != nil {
		return built, n, err
	}
	return end, n, nil
}

// buildDomainRollups counts the Flows received in [from, to) and records to as built. The
// same chunk always has the same tokens, so counting it again adds nothing twice. domainMu
// must be held.
func (s *Store) buildDomainRollups(ctx context.Context, from, to time.Time) (int, error) {
	if err := s.owned(); err != nil {
		return 0, err
	}
	flows, err := s.flowsForDomains(ctx, `received >= ? AND received < ?`, []any{from.UTC(), to.UTC()}, dayStart(from.Add(-24*time.Hour)), to.Add(flow.FutureLimit))
	if err != nil {
		return 0, err
	}
	token := fmt.Sprintf("domains/%d/%d", from.UnixMicro(), to.UnixMicro())
	for _, g := range domainGranularities {
		if err := s.appendDomainRollups(ctx, g, flows, time.Time{}, token); err != nil {
			return 0, err
		}
	}
	return len(flows), s.setTimeMarker(ctx, keyDomainsBuilt, to)
}

// flowsForDomains reads the Inbound and Outbound Flows that ended in [endFrom, endTo) and
// match where, with what Domain Rollups need. args bind the placeholders of where.
func (s *Store) flowsForDomains(ctx context.Context, where string, args []any, endFrom, endTo time.Time) ([]flow.Flow, error) {
	rows, err := s.long.Query(ctx, chconn.Build, `SELECT exporter, ifNull(local_host, ''), local_mac, start_ts, end_ts, bytes, packets, direction, domain FROM `+s.qual("flows")+`
		WHERE end_ts >= fromUnixTimestamp64Micro(?, 'UTC') AND end_ts < fromUnixTimestamp64Micro(?, 'UTC') AND `+where+`
		AND direction IN (1, 2) AND local_host IS NOT NULL`, append([]any{endFrom.UTC().UnixMicro(), endTo.UTC().UnixMicro()}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flow.Flow
	for rows.Next() {
		var f flow.Flow
		var exporter, local, mac string
		var dir uint8
		if err := rows.Scan(&exporter, &local, &mac, &f.Start, &f.End, &f.Bytes, &f.Packets, &dir, &f.Domain); err != nil {
			return nil, err
		}
		f.Start, f.End = f.Start.UTC(), f.End.UTC()
		f.Exporter, _ = netip.ParseAddr(exporter)
		f.Local, _ = netip.ParseAddr(local)
		f.LocalMAC, _ = flow.ParseMAC(mac)
		f.Direction = flow.Direction(dir)
		out = append(out, f)
	}
	return out, rows.Err()
}

type domainKey struct {
	bucket                                time.Time
	exporter, localHost, mac, registrable string
}

type domainMeasures struct {
	bytesRx, bytesTx, packetsRx, packetsTx float64
	flows                                  uint64
}

var domainGranularities = []flowdata.Granularity{flowdata.Minute, flowdata.Hour}

func domainTable(g flowdata.Granularity) flowdata.Table {
	if g == flowdata.Hour {
		return flowdata.TableDomainHour
	}
	return flowdata.TableDomainMinute
}

// appendDomainRollups adds flows' contributions to the table of g, spread over buckets as
// Rollups spread them, skipping buckets before minBucket. A token names this call, so that a retry of it
// (or of the build it belongs to) adds nothing twice; "" inserts without one.
func (s *Store) appendDomainRollups(ctx context.Context, g flowdata.Granularity, flows []flow.Flow, minBucket time.Time, token string) error {
	agg := map[domainKey]*domainMeasures{}
	for i := range flows {
		f := &flows[i]
		reg := domains.Registrable(f.Domain)
		for _, r := range rollup.Contributions(f, g.Bucket()) {
			if r.Key.Bucket.Before(minBucket) {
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
	if len(agg) == 0 {
		return nil
	}
	sp := specByTable[domainTable(g)]
	rows := make([]flowdata.Row, 0, len(agg))
	days := map[string]bool{}
	for k, m := range agg {
		rows = append(rows, flowdata.Row{k.bucket, k.exporter, k.localHost, k.mac, k.registrable, m.bytesRx, m.bytesTx, m.packetsRx, m.packetsTx, m.flows})
		days[partitionID(k.bucket)] = true
	}
	tok := ""
	if token != "" {
		tok = token + "/" + sp.name
	}
	unlock, err := s.lockShared(ctx, ids(sp.name, days))
	if err != nil {
		return err
	}
	err = s.insertToken(ctx, s.table(sp), sp, rows, tok)
	unlock()
	if err != nil {
		return err
	}
	for id := range days {
		s.markDirty(sp, id)
	}
	return nil
}

// RebuildDomainRollups recounts exporter's Flows from window on, after reprocessing
// rewrote them: their totals are removed and the Flows already counted are counted again,
// an hour of Flows at a time like the builder, so a week of Flows is never in memory at
// once. It holds the lock the builder takes, so the builder can't count Flows in between
// and lose them to the removal.
func (s *Store) RebuildDomainRollups(ctx context.Context, exporter netip.Addr, window time.Time) error {
	if err := s.owned(); err != nil {
		return err
	}
	done, err := s.domainMu.take(ctx)
	if err != nil {
		return err
	}
	defer done()
	// A chunk half stored is finished first: its rows would go with the delete below, and the
	// server drops them when they are sent again.
	built, _, err := s.finishDomainChunk(ctx)
	if err != nil || built.IsZero() {
		return err
	}
	var newest time.Time
	if err := s.long.QueryRow(ctx, chconn.Build, `SELECT max(end_ts) FROM `+s.qual("flows")+` WHERE exporter = ? AND end_ts >= fromUnixTimestamp64Micro(?, 'UTC')`,
		exporter.String(), window.UTC().UnixMicro()).Scan(&newest); err != nil {
		return err
	}
	// Every call has its own tokens, so that a retry of an insert is harmless and a second
	// rebuild of the same rows, after the delete below, is not mistaken for one.
	var r [8]byte
	_, _ = rand.Read(r[:])
	call := hex.EncodeToString(r[:])
	// One table is counted again before the next is cleared, so that a delete that is given up
	// on doesn't leave the other table empty.
	for _, g := range domainGranularities {
		sp := specByTable[domainTable(g)]
		if err := s.long.Exec(ctx, chconn.Delete, `DELETE FROM `+s.table(sp)+` WHERE exporter = ? AND bucket >= fromUnixTimestamp64Micro(?, 'UTC')`,
			exporter.String(), window.UTC().UnixMicro()); err != nil {
			// The server would still carry it out, with nothing to count the Flows again. No
			// other statement changes rows of these tables, so every mutation is this one.
			_ = s.long.Exec(context.WithoutCancel(ctx), chconn.Cleanup, `KILL MUTATION WHERE database = ? AND table = ? SYNC`, s.db, sp.name)
			return fmt.Errorf("clearing %s: %w", sp.name, err)
		}
		for from := window.UTC(); !from.After(newest); from = from.Add(domainBuildChunk) {
			flows, err := s.flowsForDomains(ctx, `received < ? AND exporter = ?`, []any{built.UTC(), exporter.String()}, from, from.Add(domainBuildChunk))
			if err != nil {
				return err
			}
			if err := s.appendDomainRollups(ctx, g, flows, window, fmt.Sprintf("rebuild/%s/%d", call, from.UnixMicro())); err != nil {
				return err
			}
		}
	}
	return nil
}
