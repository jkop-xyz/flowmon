package flowdatatest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// The write path, checked with the day operations alone: what Write, the builders,
// Reprocess, retention and the disk cap leave in the tables, with no read operation
// involved. An engine can pass these before it has any reads.
var writeCases = []testCase{
	{"RollupRowsSumPerKeyAfterCompact", testRollupSums},
	{"ACancelledCompactLeavesNothingBehind", testCompactCancelled},
	{"RollupsSpreadAFlowOverItsMinutes", testRollupSpread},
	{"InternalFlowsAreRolledUpForBothHosts", testRollupInternal},
	{"RollupsKeepTheEstimatesOfSampledFlows", testRollupSampled},
	{"DomainRollupsCountEachFlowOnce", testWriteDomainRollups},
	{"TopRemoteListsAreBuiltAndRebuilt", testWriteTopRemote},
	{"TopRemoteListsKeepFiftyAndSumTheRest", testWriteTopRemoteKeep},
	{"ReprocessRewritesOneExportersDays", testWriteReprocess},
	{"RetentionDropsOldDaysOnly", testWriteRetention},
	{"RetentionDropsDaysAhead", testWriteRetentionAhead},
	{"RetentionKeepsDataWhenTheClockIsBehind", testWriteRetentionClockBehind},
	{"RetentionKeepsDaysAheadWhenNoDayIsCurrent", testWriteRetentionNoDayCurrent},
	{"DiskCapDropsTheOldestSettledRawDaysFirst", testWriteCap},
	{"AFlowWrittenDuringReprocessIsKept", testWriteDuringReprocess},
	{"AnInterruptedReprocessIsRepairedByAnother", testReprocessInterrupted},
	{"ADayDroppedDuringReprocessStaysDropped", testDropDuringReprocess},
	{"InterfaceSamplesAreFiledInTheMiddleOfTheirInterval", testWriteInterfaceSamples},
	{"SNMPDeltasAddAndAnIncompleteHourStaysIncomplete", testWriteSNMPDeltas},
	{"DeviceHealthKeepsOnePollPerMinute", testWriteHealth},
}

var day0 = t0.Truncate(24 * time.Hour)

// canon is rows as text, sorted, with numbers rounded so sums in any order compare equal.
func canon(rs []flowdata.Row) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		s := ""
		for _, v := range r {
			if f, ok := v.(float64); ok {
				s += fmt.Sprintf("%.6f|", f)
			} else {
				s += fmt.Sprintf("%v|", v)
			}
		}
		out[i] = s
	}
	sort.Strings(out)
	return out
}

// byBucket orders Rollup rows by bucket, then by the Local Host.
func byBucket(tb flowdata.Table, rs []flowdata.Row) []flowdata.Row {
	rs = slices.Clone(rs)
	b, h := slices.Index(flowdata.Columns(tb), "bucket"), slices.Index(flowdata.Columns(tb), "local_host")
	sort.SliceStable(rs, func(i, j int) bool {
		bi, bj := rs[i][b].(time.Time), rs[j][b].(time.Time)
		if !bi.Equal(bj) {
			return bi.Before(bj)
		}
		return rs[i][h].(string) < rs[j][h].(string)
	})
	return rs
}

func cell(t *testing.T, tb flowdata.Table, r flowdata.Row, name string) any {
	t.Helper()
	i := slices.Index(flowdata.Columns(tb), name)
	if i < 0 {
		t.Fatalf("%s has no column %s", tb, name)
	}
	return r[i]
}

func num(v any) float64 {
	if u, ok := v.(uint64); ok {
		return float64(u)
	}
	return v.(float64)
}

func testRollupSums(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	// Two batches add to one key; an Inbound Flow of the same Peer and service shares its key.
	must(t, s.Write(ctx, []flow.Flow{instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 100)}))
	must(t, s.Write(ctx, []flow.Flow{instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 50),
		instant(flow.DirectionInbound, "192.168.88.44", "198.51.100.1", 443, t0.Add(time.Minute), 7)}))
	must(t, s.Compact(ctx))
	min := byBucket(flowdata.TableRollupMinute, rows(t, s, flowdata.TableRollupMinute, day0))
	if len(min) != 2 {
		t.Fatalf("minute rows: %v", min)
	}
	tb := flowdata.TableRollupMinute
	eq(t, "minute 1", [3]any{cell(t, tb, min[0], "bucket"), cell(t, tb, min[0], "bytes_tx"), cell(t, tb, min[0], "flows")}, [3]any{t0, 150.0, uint64(2)})
	eq(t, "minute 2", [3]any{cell(t, tb, min[1], "bucket"), cell(t, tb, min[1], "bytes_rx"), cell(t, tb, min[1], "flows")}, [3]any{t0.Add(time.Minute), 7.0, uint64(1)})
	hour := rows(t, s, flowdata.TableRollupHour, day0)
	if len(hour) != 1 {
		t.Fatalf("hour rows: %v", hour)
	}
	th := flowdata.TableRollupHour
	eq(t, "hour", [4]any{cell(t, th, hour[0], "bucket"), cell(t, th, hour[0], "bytes_tx"), cell(t, th, hour[0], "bytes_rx"), cell(t, th, hour[0], "flows")},
		[4]any{t0, 150.0, 7.0, uint64(3)})
	n, err := s.CountDay(ctx, tb, day0)
	must(t, err)
	eq(t, "count", n, int64(2))
}

func testRollupSpread(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, at(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, t0.Add(2*time.Minute), 120))
	must(t, s.Compact(ctx))
	min := byBucket(flowdata.TableRollupMinute, rows(t, s, flowdata.TableRollupMinute, day0))
	if len(min) != 2 {
		t.Fatalf("minute rows: %v", min)
	}
	tb := flowdata.TableRollupMinute
	eq(t, "bytes", [2]any{cell(t, tb, min[0], "bytes_tx"), cell(t, tb, min[1], "bytes_tx")}, [2]any{60.0, 60.0})
	eq(t, "the Flow is counted in its last bucket", [2]any{cell(t, tb, min[0], "flows"), cell(t, tb, min[1], "flows")}, [2]any{uint64(0), uint64(1)})
}

func testRollupInternal(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, internal(t0, t0, 100))
	must(t, s.Compact(ctx))
	min := byBucket(flowdata.TableRollupMinute, rows(t, s, flowdata.TableRollupMinute, day0))
	if len(min) != 2 {
		t.Fatalf("minute rows: %v", min)
	}
	tb := flowdata.TableRollupMinute
	eq(t, "the receiver", [3]any{cell(t, tb, min[0], "local_host"), cell(t, tb, min[0], "bytes_rx"), cell(t, tb, min[0], "bytes_tx")}, [3]any{"192.168.88.20", 100.0, 0.0})
	eq(t, "the sender", [3]any{cell(t, tb, min[1], "local_host"), cell(t, tb, min[1], "bytes_rx"), cell(t, tb, min[1], "bytes_tx")}, [3]any{"192.168.88.44", 0.0, 100.0})
	eq(t, "peer kinds", [2]any{cell(t, tb, min[0], "peer_kind"), cell(t, tb, min[1], "peer_kind")}, [2]any{uint8(2), uint8(2)})
}

func testRollupSampled(t *testing.T, newEngine NewEngine) {
	f := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 1000)
	f.SamplingRate = 10
	s := load(t, newEngine, f, instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 500))
	must(t, s.Compact(ctx))
	rs := rows(t, s, flowdata.TableRollupMinute, day0)
	eq(t, "rows", len(rs), 1)
	tb := flowdata.TableRollupMinute
	eq(t, "bytes and the part of them that is estimated", [2]any{cell(t, tb, rs[0], "bytes_tx"), cell(t, tb, rs[0], "estimated_tx")}, [2]any{1500.0, 1000.0})
}

func testWriteDomainRollups(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	built := func() time.Time {
		b, err := s.DomainRollupsBuilt(ctx)
		must(t, err)
		return b
	}
	eq(t, "nothing built yet", built().IsZero(), true)
	// The first build only says where counting starts.
	n, err := s.BuildDomainRollups(ctx, t0)
	must(t, err)
	eq(t, "first build", n, 0)
	sameTime(t, "counting starts", built(), t0.Add(-flowdata.DomainRollupDelay))
	must(t, s.Write(ctx, []flow.Flow{
		withDomain(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 300), "www.example.com"),
		instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.2", 443, t0, 100),
		withDomain(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0.Add(10*time.Minute), 900), "www.example.com"), // not counted yet
	}))
	now := t0.Add(flowdata.DomainRollupDelay + time.Minute)
	n, err = s.BuildDomainRollups(ctx, now)
	must(t, err)
	eq(t, "Flows counted", n, 2)
	n, err = s.BuildDomainRollups(ctx, now)
	must(t, err)
	eq(t, "counted again", n, 0)
	sameTime(t, "counted through", built(), now.Add(-flowdata.DomainRollupDelay).Truncate(time.Minute))
	must(t, s.Compact(ctx))
	for _, tb := range []flowdata.Table{flowdata.TableDomainMinute, flowdata.TableDomainHour} {
		rs := rows(t, s, tb, day0)
		got := map[string]float64{}
		for _, r := range rs {
			got[cell(t, tb, r, "registrable").(string)] += cell(t, tb, r, "bytes_tx").(float64)
		}
		eq(t, string(tb), got, map[string]float64{"example.com": 300, "": 100})
	}
}

func testWriteTopRemote(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	must(t, s.Write(ctx, []flow.Flow{peerFlow("198.51.100.8", t0.Add(-30*time.Minute), t0.Add(-20*time.Minute), 1000)}))
	late := t0.Add(36 * time.Hour)
	n, err := s.BuildTopRemote(ctx, late, time.Minute)
	must(t, err)
	if n == 0 {
		t.Fatal("no period was built")
	}
	n, err = s.BuildTopRemote(ctx, late, time.Minute)
	must(t, err)
	eq(t, "built periods are not built again", n, 0)
	list := func(tb flowdata.Table) (float64, int) {
		rs := rows(t, s, tb, day0)
		return sumColumn(t, tb, rs, "bytes_tx"), len(rs)
	}
	tx, rows1 := list(flowdata.TableTopRemoteDay)
	eq(t, "the day's list", [2]any{tx, rows1}, [2]any{1000.0, 1})
	tx, rows1 = list(flowdata.TableTopRemoteHour)
	eq(t, "the hours' lists", [2]any{tx, rows1}, [2]any{1000.0, 1})
	// A late Flow changes a built period, which is built again.
	must(t, s.Write(ctx, []flow.Flow{peerFlow("198.51.100.9", t0.Add(-25*time.Minute), t0.Add(-24*time.Minute), 400)}))
	n, err = s.BuildTopRemote(ctx, late, time.Minute)
	must(t, err)
	if n == 0 {
		t.Error("a late Flow did not make its periods build again")
	}
	tx, rows1 = list(flowdata.TableTopRemoteDay)
	eq(t, "the day's list after a late Flow", [2]any{tx, rows1}, [2]any{1400.0, 2})
	// Dropping the lists forgets they were built.
	dropped, err := s.DropDay(ctx, flowdata.TableTopRemoteDay, day0)
	must(t, err)
	eq(t, "dropped", dropped, true)
	n, err = s.BuildTopRemote(ctx, late, time.Minute)
	must(t, err)
	if n == 0 {
		t.Error("a dropped list was not built again")
	}
	tx, _ = list(flowdata.TableTopRemoteDay)
	eq(t, "the day's list built again", tx, 1400.0)
}

func testWriteTopRemoteKeep(t *testing.T, newEngine NewEngine) {
	var fs []flow.Flow
	var all float64
	for i := 1; i <= 52; i++ {
		fs = append(fs, peerFlow(fmt.Sprintf("203.0.113.%d", i), t0, t0, uint64(i*1000)))
		all += float64(i * 1000)
	}
	s := load(t, newEngine, fs...)
	_, err := s.BuildTopRemote(ctx, t0.Add(36*time.Hour), time.Minute)
	must(t, err)
	rs := rows(t, s, flowdata.TableTopRemoteDay, day0)
	eq(t, "50 Remote IPs and the rest", len(rs), 51)
	eq(t, "they add up", sumColumn(t, flowdata.TableTopRemoteDay, rs, "bytes_tx"), all)
	for _, r := range rs {
		if cell(t, flowdata.TableTopRemoteDay, r, "remote_ip") == "" {
			eq(t, "the rest", [2]any{cell(t, flowdata.TableTopRemoteDay, r, "bytes_tx"), cell(t, flowdata.TableTopRemoteDay, r, "flows")}, [2]any{3000.0, 2.0})
		}
	}
}

// Reprocessing one Exporter's day gives the Rollups a fresh write of the reclassified
// Flows would, and leaves the other Exporter's alone.
func testWriteReprocess(t *testing.T, newEngine NewEngine) {
	mk := func(exp string, dir flow.Direction, peer string, when time.Time, bytes uint64) flow.Flow {
		f := at(dir, "192.168.88.44", peer, 443, when, when, bytes)
		f.Exporter = addr(exp)
		return f
	}
	flows := []flow.Flow{
		mk("192.0.2.1", flow.DirectionOutbound, "198.51.100.1", t0, 100),
		mk("192.0.2.1", flow.DirectionInbound, "198.51.100.2", t0.Add(time.Minute), 40),
		mk("192.0.2.1", flow.DirectionOutbound, "198.51.100.1", t0.Add(25*time.Hour), 10), // the next day
		mk("192.0.2.2", flow.DirectionOutbound, "198.51.100.1", t0, 7),
	}
	s := load(t, newEngine, flows...)
	must(t, s.Compact(ctx))
	rs, ok := s.(flowdata.ReprocessStore)
	if !ok {
		t.Fatal("the engine is not a flowdata.ReprocessStore")
	}
	var progress []time.Time
	n, window, err := flowdata.Reprocess(ctx, rs, exporter, day0, func(f *flow.Flow) { f.PeerCountry, f.PeerASN = "NL", 64496 },
		func(day time.Time, _ int) { progress = append(progress, day) }, nil)
	must(t, err)
	eq(t, "Flows rewritten", n, 3)
	sameTime(t, "window", window, day0)
	eq(t, "days reported", progress, []time.Time{day0, day0.Add(24 * time.Hour)})
	must(t, s.Compact(ctx))

	// The same Flows, classified before they are written.
	want := newEngine(t)
	var classified []flow.Flow
	for _, f := range flows {
		if f.Exporter == exporter {
			f.PeerCountry, f.PeerASN = "NL", 64496
		}
		classified = append(classified, f)
	}
	must(t, want.Write(ctx, classified))
	must(t, want.Compact(ctx))
	for _, tb := range []flowdata.Table{flowdata.TableRollupMinute, flowdata.TableRollupHour} {
		for _, d := range []time.Time{day0, day0.Add(24 * time.Hour)} {
			eq(t, fmt.Sprintf("%s of %s", tb, d.Format("2006-01-02")), canon(rows(t, s, tb, d)), canon(rows(t, want, tb, d)))
		}
	}
	// And the raw Flows: only the Exporter's were reclassified.
	countries := map[string]int{}
	for _, d := range []time.Time{day0, day0.Add(24 * time.Hour)} {
		for _, r := range rows(t, s, flowdata.TableFlows, d) {
			f := flowdata.FlowFromRow(r)
			countries[f.Exporter.String()+"/"+f.PeerCountry]++
		}
	}
	eq(t, "raw Flows", countries, map[string]int{"192.0.2.1/NL": 3, "192.0.2.2/": 1})
}

func testWriteRetention(t *testing.T, newEngine NewEngine) {
	old := day0.Add(-10 * 24 * time.Hour)
	s := load(t, newEngine, instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, old.Add(12*time.Hour), 100),
		instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 200))
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{query(old.Add(12*time.Hour), "192.168.88.44", "a.example"), query(t0, "192.168.88.44", "b.example")}))
	must(t, s.Compact(ctx))
	dropped, err := flowdata.ApplyRetention(ctx, s, flowdata.DefaultRetention(), t0, 37*time.Minute)
	must(t, err)
	eq(t, "dropped", dropped, []string{"dns_20261108", "flows_20261108"})
	for tb, want := range map[flowdata.Table][]time.Time{
		flowdata.TableFlows: {day0}, flowdata.TableDNS: {day0}, flowdata.TableRollupMinute: {old, day0}, flowdata.TableTopRemoteDay: {old},
	} {
		days, err := s.Days(ctx, tb)
		must(t, err)
		eq(t, string(tb)+" days", days, want)
	}
	// The raw day went with its Top Remote IPs list built first.
	rs := rows(t, s, flowdata.TableTopRemoteDay, old)
	eq(t, "the dropped day's list", sumColumn(t, flowdata.TableTopRemoteDay, rs, "bytes_tx"), 100.0)
	// Nothing is dropped twice, and a later retention drops what has aged since.
	dropped, err = flowdata.ApplyRetention(ctx, s, flowdata.DefaultRetention(), t0, 37*time.Minute)
	must(t, err)
	eq(t, "dropped again", len(dropped), 0)
	dropped, err = flowdata.ApplyRetention(ctx, s, flowdata.DefaultRetention(), t0.Add(100*24*time.Hour), 37*time.Minute)
	must(t, err)
	eq(t, "a hundred days later", slices.Contains(dropped, "rollup_minute_20261118"), true)
}

// aheadFlow is a Flow dated at when that arrived at t0.
func aheadFlow(when time.Time) flow.Flow {
	f := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, when, 1)
	f.Received = t0
	return f
}

func testWriteRetentionAhead(t *testing.T, newEngine NewEngine) {
	// Today and tomorrow stay. Ten days ahead is in this month, so its day goes but the
	// month's hour Rollups stay; a month ahead takes its month's hour Rollups with it.
	tomorrow, later, nextMonth := t0.Add(20*time.Hour), t0.Add(10*24*time.Hour), t0.Add(30*24*time.Hour)
	s := load(t, newEngine, aheadFlow(t0), aheadFlow(tomorrow), aheadFlow(later), aheadFlow(nextMonth))
	dropped, err := flowdata.ApplyRetention(ctx, s, flowdata.DefaultRetention(), t0, 37*time.Minute)
	must(t, err)
	eq(t, "dropped", dropped, []string{"flows_20261128", "flows_20261218", "rollup_hour_202612", "rollup_minute_20261128", "rollup_minute_20261218"})
	for tb, want := range map[flowdata.Table][]time.Time{
		flowdata.TableFlows: {day0, day0.Add(24 * time.Hour)}, flowdata.TableRollupMinute: {day0, day0.Add(24 * time.Hour)},
		flowdata.TableTopRemoteDay: nil,
	} {
		days, err := s.Days(ctx, tb)
		must(t, err)
		eq(t, string(tb)+" days", days, want)
	}
	days, err := s.Days(ctx, flowdata.TableRollupHour)
	must(t, err)
	eq(t, "hour Rollups of this month", len(days) > 0 && days[len(days)-1].Month() == time.November, true)
}

func testWriteRetentionClockBehind(t *testing.T, newEngine NewEngine) {
	// The host clock is behind, e.g. after a boot before the time was synced. Three days
	// behind, the older day still looks current, so only the stored arrivals show that
	// today's data isn't ahead.
	for _, behind := range []time.Duration{3 * 24 * time.Hour, 30 * 24 * time.Hour} {
		s := load(t, newEngine, aheadFlow(t0), aheadFlow(t0.Add(-48*time.Hour)))
		dropped, err := flowdata.ApplyRetention(ctx, s, flowdata.DefaultRetention(), t0.Add(-behind), 37*time.Minute)
		must(t, err)
		eq(t, fmt.Sprintf("%v behind: dropped", behind), len(dropped), 0)
		days, err := s.Days(ctx, flowdata.TableFlows)
		must(t, err)
		eq(t, fmt.Sprintf("%v behind: raw days", behind), days, []time.Time{day0.Add(-48 * time.Hour), day0})
	}
}

func testWriteRetentionNoDayCurrent(t *testing.T, newEngine NewEngine) {
	// Every stored day is a month ahead: the clock and the data disagree, so keep it.
	s := load(t, newEngine, aheadFlow(t0.Add(30*24*time.Hour)))
	dropped, err := flowdata.ApplyRetention(ctx, s, flowdata.DefaultRetention(), t0, 37*time.Minute)
	must(t, err)
	eq(t, "dropped", len(dropped), 0)
	days, err := s.Days(ctx, flowdata.TableFlows)
	must(t, err)
	eq(t, "raw days", days, []time.Time{day0.Add(30 * 24 * time.Hour)})
}

func testWriteCap(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	days := []time.Time{day0.AddDate(0, 0, -3), day0.AddDate(0, 0, -2), day0.AddDate(0, 0, -1), day0}
	for _, d := range days {
		var fs []flow.Flow
		for i := range 3000 {
			f := instant(flow.DirectionOutbound, "192.168.88.44", fmt.Sprintf("198.51.%d.%d", 100+i/250, i%250+1), uint16(1024+i), d.Add(time.Duration(i)*time.Second), uint64(1000+i))
			f.Fields = []byte{byte(i), byte(i >> 8), 7, 7, byte(i * 31), 1, 2, 3}
			fs = append(fs, f)
		}
		must(t, s.Write(ctx, fs))
	}
	must(t, s.Compact(ctx))
	_, err := s.BuildTopRemote(ctx, t0, 37*time.Minute)
	must(t, err)
	size, err := s.Size(ctx)
	must(t, err)
	if size <= 0 {
		t.Fatalf("size %d", size)
	}
	var c flowdata.Cap
	dropped, err := c.Enforce(ctx, s, size/2, t0, 37*time.Minute)
	must(t, err)
	if len(dropped) == 0 || dropped[0] != "flows_20261115" {
		t.Fatalf("dropped %v, want the oldest raw day first", dropped)
	}
	for _, name := range dropped {
		if name == "flows_20261118" || name == "rollup_minute_20261118" {
			t.Errorf("the cap dropped %s, which may still receive Flows or is the newest minute Rollups", name)
		}
	}
	st := c.Status()
	eq(t, "status", [3]any{st.Max, st.LastDrop, slices.Equal(st.Dropped, dropped)}, [3]any{size / 2, t0, true})
	// A cap the Flow Data is under drops nothing.
	size, err = s.Size(ctx)
	must(t, err)
	dropped, err = c.Enforce(ctx, s, size+1, t0, 37*time.Minute)
	must(t, err)
	eq(t, "under the cap", len(dropped), 0)
}

// Flows that ingest writes while Reprocess runs are once in raw Flows and once in everything
// derived from them, whether they are the Exporter's own or another's, and whether they
// belong to a day being rewritten, one rewritten already or one that begins meanwhile.
func testWriteDuringReprocess(t *testing.T, newEngine NewEngine) {
	other := addr("192.0.2.2")
	mk := func(exp netip.Addr, when time.Time, bytes uint64) flow.Flow {
		f := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, when, bytes)
		f.Exporter = exp
		return f
	}
	yesterday, tomorrow := t0.Add(-24*time.Hour), t0.Add(24*time.Hour)
	seed := []flow.Flow{mk(exporter, yesterday, 10), mk(exporter, t0, 10), mk(other, yesterday, 20), mk(other, t0, 20)}
	s := load(t, newEngine, seed...)
	rs, ok := s.(flowdata.ReprocessStore)
	if !ok {
		t.Fatal("the engine is not a flowdata.ReprocessStore")
	}
	// Domain Rollups count what was received from here on.
	_, err := s.BuildDomainRollups(ctx, yesterday.Add(-time.Hour))
	must(t, err)

	want := map[string][2]float64{} // Flows and bytes, by Exporter
	var mu sync.Mutex
	count := func(fs []flow.Flow) {
		mu.Lock()
		defer mu.Unlock()
		for i := range fs {
			k := fs[i].Exporter.String()
			want[k] = [2]float64{want[k][0] + 1, want[k][1] + float64(fs[i].Bytes)}
		}
	}
	count(seed)
	write := func(bytes uint64) error {
		var fs []flow.Flow
		for _, when := range []time.Time{yesterday, t0, tomorrow} {
			fs = append(fs, mk(exporter, when.Add(time.Minute), bytes), mk(other, when.Add(time.Minute), bytes))
			if when.Equal(yesterday) {
				continue
			}
			// A Flow that began the day before puts part of its bytes in that day's Rollups.
			long := mk(exporter, when, 60_000)
			long.Start = long.End.Truncate(24 * time.Hour).Add(-time.Minute)
			long.End = long.Start.Add(2 * time.Minute)
			fs = append(fs, long)
		}
		if err := s.Write(ctx, fs); err != nil {
			return err
		}
		count(fs)
		return nil
	}
	// One writer never stops, one write starts in the middle of each day's rewrite, and one
	// lands right after a day is rewritten.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := write(3); err != nil {
				t.Error(err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	_, _, err = flowdata.Reprocess(ctx, rs, exporter, yesterday, func(f *flow.Flow) {
		if f.Bytes == 10 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := write(5); err != nil {
					t.Error(err)
				}
			}()
			time.Sleep(50 * time.Millisecond) // the write is under way while the day is rebuilt
		}
		f.PeerCountry = "NL"
	}, func(time.Time, int) { must(t, write(1000)) }, nil)
	close(stop)
	wg.Wait()
	must(t, err)

	must(t, s.Compact(ctx))
	_, err = s.BuildDomainRollups(ctx, tomorrow.Add(48*time.Hour))
	must(t, err)
	_, err = s.BuildTopRemote(ctx, tomorrow.Add(48*time.Hour), time.Minute)
	must(t, err)
	sums := func(tb flowdata.Table) map[string][2]float64 {
		out := map[string][2]float64{}
		for _, day := range []time.Time{yesterday, t0, tomorrow} {
			for _, r := range rows(t, s, tb, day.Truncate(24*time.Hour)) {
				n, bytes := 1.0, "bytes"
				if tb != flowdata.TableFlows {
					n, bytes = num(cell(t, tb, r, "flows")), "bytes_tx"
				}
				exp := cell(t, tb, r, "exporter").(string)
				out[exp] = [2]float64{out[exp][0] + n, out[exp][1] + num(cell(t, tb, r, bytes))}
			}
		}
		return out
	}
	for _, tb := range []flowdata.Table{flowdata.TableFlows, flowdata.TableRollupMinute, flowdata.TableRollupHour,
		flowdata.TableDomainMinute, flowdata.TableDomainHour, flowdata.TableTopRemoteHour} {
		got := sums(tb)
		for exp, w := range want {
			// Shares of a Flow are rounded, so they add up to it only nearly.
			if g := got[exp]; math.Abs(g[0]-w[0]) > 0.01 || math.Abs(g[1]-w[1]) > 0.5 {
				t.Errorf("%s of %s: %v Flows and bytes, want %v", tb, exp, g, w)
			}
		}
	}
}

// A Reprocess that stopped at any point, with Flows written before and after, leaves
// nothing that the next one doesn't put right.
func testReprocessInterrupted(t *testing.T, newEngine NewEngine) {
	yesterday := t0.Add(-24 * time.Hour)
	mk := func(when time.Time) flow.Flow {
		f := outbound(when, when, 100)
		f.Exporter = exporter
		return f
	}
	s := load(t, newEngine, mk(yesterday), mk(t0))
	rs, ok := s.(flowdata.ReprocessStore)
	if !ok {
		t.Skip("the engine can't reprocess")
	}
	_, err := s.BuildDomainRollups(ctx, yesterday.Add(-time.Hour))
	must(t, err)
	flows := 2.0
	classify := func(f *flow.Flow) { f.PeerCountry = "NL" }
	stopped := errors.New("stopped")
	steps := []struct {
		name string
		run  func(cctx context.Context, cancel func()) error
	}{
		{"in the first day", func(cctx context.Context, cancel func()) error {
			_, _, err := flowdata.Reprocess(cctx, rs, exporter, yesterday, classify, nil,
				func(context.Context, []flow.Flow) error { return stopped })
			return err
		}},
		{"between two days", func(cctx context.Context, cancel func()) error {
			_, _, err := flowdata.Reprocess(cctx, rs, exporter, yesterday, classify, func(day time.Time, _ int) {
				if day.Before(t0.Truncate(24 * time.Hour)) {
					cancel()
				}
			}, nil)
			return err
		}},
		{"before the Rollups of the last day", func(cctx context.Context, cancel func()) error {
			_, _, err := flowdata.Reprocess(cctx, rs, exporter, yesterday, classify, func(day time.Time, _ int) {
				if day.Equal(t0.Truncate(24 * time.Hour)) {
					cancel()
				}
			}, nil)
			return err
		}},
	}
	for _, st := range steps {
		cctx, cancel := context.WithCancel(ctx)
		err := st.run(cctx, cancel)
		cancel()
		if err == nil {
			t.Fatalf("%s: the Reprocess was meant to stop", st.name)
		}
		must(t, s.Write(ctx, []flow.Flow{mk(yesterday.Add(time.Minute)), mk(t0.Add(time.Minute))}))
		flows += 2
		_, _, err = flowdata.Reprocess(ctx, rs, exporter, yesterday, classify, nil, nil)
		must(t, err)
		for _, tb := range []flowdata.Table{flowdata.TableFlows, flowdata.TableRollupMinute, flowdata.TableRollupHour} {
			n := 0.0
			for _, day := range []time.Time{yesterday, t0} {
				for _, r := range rows(t, s, tb, day.Truncate(24*time.Hour)) {
					if c := cell(t, tb, r, "peer_country"); c != "NL" {
						t.Errorf("%s: a row of %s has country %v", st.name, tb, c)
					}
					if tb == flowdata.TableFlows {
						n++
					} else {
						n += num(cell(t, tb, r, "flows"))
					}
				}
			}
			if math.Abs(n-flows) > 0.01 {
				t.Errorf("%s: %v Flows in %s after the next Reprocess, want %v", st.name, n, tb, flows)
			}
		}
	}
}

// Retention may drop a day that is being rewritten. It stays dropped, and its Rollups,
// which are kept longer, are counted from all of its Flows.
func testDropDuringReprocess(t *testing.T, newEngine NewEngine) {
	const n = 25_000 // more than an engine reads or stages at once
	fs := make([]flow.Flow, n)
	for i := range fs {
		fs[i] = outbound(t0, t0, 100)
		fs[i].Exporter = exporter
	}
	s := load(t, newEngine, fs...)
	rs, ok := s.(flowdata.ReprocessStore)
	if !ok {
		t.Skip("the engine can't reprocess")
	}
	day := t0.Truncate(24 * time.Hour)
	var once sync.Once
	_, _, err := flowdata.Reprocess(ctx, rs, exporter, day, func(*flow.Flow) {
		once.Do(func() {
			_, err := s.DropDay(ctx, flowdata.TableFlows, day)
			must(t, err)
			must(t, s.Compact(ctx))
		})
	}, nil, nil)
	must(t, err)
	if days, err := s.Days(ctx, flowdata.TableFlows); err != nil || len(days) != 0 {
		t.Errorf("raw days %v, %v, want none", days, err)
	}
	for _, tb := range []flowdata.Table{flowdata.TableRollupMinute, flowdata.TableRollupHour} {
		got := 0.0
		for _, r := range rows(t, s, tb, day) {
			got += num(cell(t, tb, r, "flows"))
		}
		if math.Abs(got-n) > 0.01 {
			t.Errorf("%s counts %v Flows, want %d", tb, got, n)
		}
	}
}

func testWriteInterfaceSamples(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	// A sample belongs to the middle of its interval, not to the end of its poll.
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{
		{Source: "sw1", IfIndex: 1, At: t0.Add(30 * time.Second), Seconds: 60, InOctets: 100, OutOctets: 10, InPackets: 3, InErrors: 1},
		{Source: "sw1", IfIndex: 1, At: t0.Add(90 * time.Second), Seconds: 60, InOctets: 50},
		{Source: "sw1", IfIndex: 1, At: t0.Add(30 * time.Second), Seconds: 60, InOctets: 1},
	}))
	must(t, s.Compact(ctx))
	tb := flowdata.TableIfaceMinute
	min := byBucket2(tb, rows(t, s, tb, day0))
	if len(min) != 2 {
		t.Fatalf("minute rows: %v", min)
	}
	eq(t, "first minute", [4]any{cell(t, tb, min[0], "bucket"), cell(t, tb, min[0], "in_octets"), cell(t, tb, min[0], "seconds"), cell(t, tb, min[0], "in_errors")},
		[4]any{t0, uint64(101), 120.0, uint64(1)})
	eq(t, "second minute", [2]any{cell(t, tb, min[1], "bucket"), cell(t, tb, min[1], "in_octets")}, [2]any{t0.Add(time.Minute), uint64(50)})
	th := flowdata.TableIfaceHour
	hr := rows(t, s, th, day0)
	if len(hr) != 1 {
		t.Fatalf("hour rows: %v", hr)
	}
	eq(t, "hour", [4]any{cell(t, th, hr[0], "bucket"), cell(t, th, hr[0], "in_octets"), cell(t, th, hr[0], "out_octets"), cell(t, th, hr[0], "seconds")},
		[4]any{t0, uint64(151), uint64(10), 180.0})
}

func byBucket2(tb flowdata.Table, rs []flowdata.Row) []flowdata.Row {
	rs = slices.Clone(rs)
	b := slices.Index(flowdata.Columns(tb), "bucket")
	sort.SliceStable(rs, func(i, j int) bool { return rs[i][b].(time.Time).Before(rs[j][b].(time.Time)) })
	return rs
}

func testWriteSNMPDeltas(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	h := t0.Truncate(time.Hour)
	for _, d := range []flowdata.SNMPHour{{Hour: h, InOctets: 5, OutOctets: 6, InPackets: 7, OutPackets: 8, Complete: true}, {Hour: h, InOctets: 1, Complete: false}} {
		must(t, s.AddSNMPDelta(ctx, exporter, "ether1", d))
	}
	must(t, s.AddSNMPDelta(ctx, exporter, "ether2", flowdata.SNMPHour{Hour: h.Add(time.Hour), InOctets: 9, Complete: true}))
	got := canon(rows(t, s, flowdata.TableSNMPHour, day0))
	want := canon([]flowdata.Row{{"192.0.2.1", "ether1", h, uint64(6), uint64(6), uint64(7), uint64(8), false}, {"192.0.2.1", "ether2", h.Add(time.Hour), uint64(9), uint64(0), uint64(0), uint64(0), true}})
	eq(t, "SNMP hours: deltas add, an incomplete one makes the hour incomplete", got, want)
	// An imported hour replaces the one the engine has, and is imported again as itself.
	repl := flowdata.Row{"192.0.2.1", "ether1", h, uint64(100), uint64(0), uint64(0), uint64(0), true}
	must(t, s.ImportDay(ctx, flowdata.TableSNMPHour, day0, stream([]flowdata.Row{repl})))
	must(t, s.ImportDay(ctx, flowdata.TableSNMPHour, day0, stream([]flowdata.Row{repl})))
	n, err := s.CountDay(ctx, flowdata.TableSNMPHour, day0)
	must(t, err)
	eq(t, "hours after the imports", n, int64(2))
	for _, r := range rows(t, s, flowdata.TableSNMPHour, day0) {
		if r[1] == "ether1" {
			eq(t, "the imported hour", r, repl)
		}
	}
}

func testWriteHealth(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	h := t0.Truncate(time.Hour)
	poll := func(at time.Time, v float64) {
		must(t, s.WriteHealth(ctx, series.Health{Source: "ap", At: at, Metrics: map[string]float64{"cpu": v}}))
	}
	poll(t0, 10)
	poll(t0.Add(time.Second), 99) // the same minute: dropped
	poll(t0.Add(time.Minute), 30)
	must(t, s.Compact(ctx))
	min := rows(t, s, flowdata.TableHealthMinute, day0)
	eq(t, "minute rows", len(min), 2)
	eq(t, "sum of the minutes", sumColumn(t, flowdata.TableHealthMinute, min, "value"), 40.0)
	eq(t, "hour", rows(t, s, flowdata.TableHealthHour, day0), []flowdata.Row{{h, "ap", "cpu", 40.0, uint32(2), 10.0, 30.0}})
}

// What a cancelled Compact didn't get to is done by the next one. A store move counts rows
// after a Compact, so rows left behind would make a day differ from its copy for good.
func testCompactCancelled(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	for range 3 {
		must(t, s.Write(ctx, []flow.Flow{outbound(t0, t0, 100)}))
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_ = s.Compact(cancelled)
	must(t, s.Compact(ctx))
	for _, tb := range []flowdata.Table{flowdata.TableRollupMinute, flowdata.TableRollupHour} {
		n, err := s.CountDay(ctx, tb, t0)
		must(t, err)
		if n != 1 {
			t.Errorf("%s has %d rows for one key", tb, n)
		}
	}
}
