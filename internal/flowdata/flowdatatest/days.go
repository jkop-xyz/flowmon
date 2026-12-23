package flowdatatest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

var dayCases = []testCase{
	{"DaysOfEveryTable", testDaysEveryTable},
	{"DaysMoveBetweenEngines", testDaysMove},
	{"MoveCarriesOwnersFirstSeenSNMPHoursAndMarker", testMoveCarries},
	{"ImportSetMergesAndIsRepeatable", testImportSetMerges},
	{"ImportSetKeepsTheLaterMarker", testMarkerLaterWins},
	{"DropSetsClearsEverySet", testDropSets},
	{"SumsSeeWhatACountCant", testSums},
	{"TopRemoteStateIsCopiedWithTheLists", testTopState},
	{"FlowRowsRoundTrip", testFlowRows},
	{"DaysAreUTCDays", testDayBoundaries},
	{"ImportDayAdds", testImportDay},
	{"ReplaceDayIsAllOrNothing", testReplaceDay},
	{"CountDayCountsPartialRowsOnce", testCountPartial},
	{"DropDay", testDropDay},
	{"DropDayOfRawFlowsKeepsTheTopRemoteIPs", testDropRawKeepsTopRemote},
	{"SizeIsOfTheData", testSize},
}

var (
	snmpHour = flowdata.SNMPHour{Hour: t0.Truncate(time.Hour), InOctets: 5, OutOctets: 6, InPackets: 7, OutPackets: 8, Complete: true}
	seenASN  = flowdata.Seen{MAC: phoneMAC.String(), Dimension: flowdata.SeenASN, Value: "64496", FirstSeen: t0, LastSeen: t0}
)

// moveAll copies all of from's Flow Data to to with the day and set operations alone: every
// Table day, then every Set. It loops over flowdata.Tables and flowdata.AllSets, so a
// piece of Flow Data that is in neither is not moved and the move cases fail.
func moveAll(t *testing.T, from, to flowdata.Store) {
	t.Helper()
	for _, tb := range flowdata.Tables {
		days, err := from.Days(ctx, tb)
		must(t, err)
		for _, d := range days {
			rs := rows(t, from, tb, d)
			if len(rs) == 0 {
				continue
			}
			must(t, to.ImportDay(ctx, tb, d, stream(rs)))
			n, err := to.CountDay(ctx, tb, d)
			must(t, err)
			eq(t, string(tb)+" copied", n, int64(len(rs)))
		}
	}
	for _, set := range flowdata.AllSets {
		var rs []flowdata.Row
		must(t, from.ExportSet(ctx, set, func(b []flowdata.Row) error { rs = append(rs, b...); return nil }))
		must(t, to.ImportSet(ctx, set, stream(rs)))
		n, err := to.CountSet(ctx, set)
		must(t, err)
		eq(t, string(set)+" copied", n, int64(len(rs)))
	}
}

// filled gives every Table some rows on t0's day, and Flow Data that exists only after
// the builders ran (Domain Rollups, Top Remote IPs).
func filled(t *testing.T, s flowdata.Store) {
	t.Helper()
	f := withMAC(withGeo(withDomain(peerFlow("198.51.100.8", t0.Add(-30*time.Minute), t0.Add(-20*time.Minute), 1000), "www.example.com"), "US", 64496, "Org A"), phoneMAC)
	g := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.9", 443, t0, 500)
	_, err := s.BuildDomainRollups(ctx, t0.Add(-time.Hour))
	must(t, err)
	must(t, s.Write(ctx, []flow.Flow{f, g}))
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{query(t0, "192.168.88.44", "example.com", "198.51.100.8")}))
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{{Source: "sw1", IfIndex: 1, At: t0, Seconds: 60, InOctets: 100, OutOctets: 10}}))
	must(t, s.WriteHealth(ctx, series.Health{Source: "ap", At: t0, Metrics: map[string]float64{"cpu": 10}}))
	must(t, s.AddSNMPDelta(ctx, exporter, "ether1", snmpHour))
	must(t, s.RecordSeen(ctx, []flowdata.Seen{seenASN}))
	must(t, s.Compact(ctx))
	_, err = s.BuildDomainRollups(ctx, t0.Add(2*time.Hour))
	must(t, err)
	_, err = s.BuildTopRemote(ctx, t0.Add(36*time.Hour), time.Minute)
	must(t, err)
}

func testDaysEveryTable(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	for _, tb := range flowdata.Tables {
		days, err := s.Days(ctx, tb)
		must(t, err)
		eq(t, string(tb)+" of an empty engine", len(days), 0)
		n, err := s.CountDay(ctx, tb, t0.Truncate(24*time.Hour))
		must(t, err)
		eq(t, string(tb)+" count of an empty day", n, int64(0))
		eq(t, string(tb)+" rows of an empty day", len(rows(t, s, tb, t0.Truncate(24*time.Hour))), 0)
	}
	filled(t, s)
	day := t0.Truncate(24 * time.Hour)
	for _, tb := range flowdata.Tables {
		days, err := s.Days(ctx, tb)
		must(t, err)
		if !slices.ContainsFunc(days, day.Equal) {
			t.Errorf("%s: days %v don't include %v", tb, days, day)
		}
		if !slices.IsSortedFunc(days, func(a, b time.Time) int { return a.Compare(b) }) {
			t.Errorf("%s: days %v aren't oldest first", tb, days)
		}
		for _, d := range days {
			if d.Location() != time.UTC || d != d.Truncate(24*time.Hour) {
				t.Errorf("%s: day %v is not a UTC midnight", tb, d)
			}
		}
		rs := rows(t, s, tb, day)
		if len(rs) == 0 {
			t.Errorf("%s: no rows on %v", tb, day)
		}
		n, err := s.CountDay(ctx, tb, day)
		must(t, err)
		eq(t, string(tb)+" count against rows", n, int64(len(rs)))
		for _, r := range rs {
			if len(r) != len(flowdata.Columns(tb)) {
				t.Fatalf("%s: %d values for %d columns", tb, len(r), len(flowdata.Columns(tb)))
			}
		}
	}
}

func testDaysMove(t *testing.T, newEngine NewEngine) {
	from, to := newEngine(t), newEngine(t)
	filled(t, from)
	moveAll(t, from, to)
	must(t, to.Compact(ctx))
	// What every screen answers is the same on both.
	day := t0.Truncate(24 * time.Hour)
	for name, ask := range map[string]func(flowdata.Store) (any, error){
		"top hosts": func(s flowdata.Store) (any, error) {
			return s.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: day, To: day.Add(24 * time.Hour)})
		},
		"top ports": func(s flowdata.Store) (any, error) {
			return s.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopServicePorts, From: day, To: day.Add(time.Hour * 24)})
		},
		"bandwidth": func(s flowdata.Store) (any, error) {
			return s.Bandwidth(ctx, flowdata.BandwidthQuery{From: day, To: day.Add(24 * time.Hour)})
		},
		"flows": func(s flowdata.Store) (any, error) {
			return s.Flows(ctx, flowdata.FlowQuery{From: day, To: day.Add(24 * time.Hour), Limit: 10})
		},
		"domains": func(s flowdata.Store) (any, error) {
			return s.TopDomains(ctx, flowdata.DomainQuery{From: day, To: day.Add(24 * time.Hour)})
		},
		"dns": func(s flowdata.Store) (any, error) {
			return s.DNSSummary(ctx, flowdata.DNSFilter{From: day, To: day.Add(24 * time.Hour)})
		},
		"interfaces": func(s flowdata.Store) (any, error) {
			pts, _, err := s.InterfaceSeries(ctx, "sw1", 1, day, day.Add(time.Hour*24))
			return pts, err
		},
		"health": func(s flowdata.Store) (any, error) {
			pts, _, err := s.HealthSeries(ctx, "ap", day, day.Add(24*time.Hour))
			return pts, err
		},
		"remotes": func(s flowdata.Store) (any, error) {
			return s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: day, To: day.Add(24 * time.Hour), Now: t0.Add(36 * time.Hour)})
		},
	} {
		a, err := ask(from)
		must(t, err)
		b, err := ask(to)
		must(t, err)
		// Flow IDs may name the engine, so only the rest of a Flow page is compared.
		if p, ok := a.(flowdata.FlowPage); ok {
			q := b.(flowdata.FlowPage)
			eq(t, "flows total", q.Total, p.Total)
			eq(t, "flows total is both", p.Total, 2)
			for i := range p.Items {
				p.Items[i].ID, q.Items[i].ID = "", ""
			}
			a, b = p, q
		}
		eq(t, name+" after the move", b, a)
	}
}

// The Flow Data that has no Table: names of ASN Owners, first-seen records and how far
// Domain Rollups are counted (the Sets), and SNMP hours (a Table of its own).
func testMoveCarries(t *testing.T, newEngine NewEngine) {
	from, to := newEngine(t), newEngine(t)
	filled(t, from)
	moveAll(t, from, to)
	eq(t, "ASN Owner", to.ASNName(64496), "Org A")
	got, err := to.SeenOf(ctx, phoneMAC.String(), nil, 0)
	must(t, err)
	eq(t, "first-seen records", got, []flowdata.Seen{seenASN})
	hs, err := to.SNMPHours(ctx, exporter, "ether1", snmpHour.Hour, snmpHour.Hour.Add(time.Hour))
	must(t, err)
	eq(t, "SNMP hours", hs, []flowdata.SNMPHour{snmpHour})
	was, err := from.DomainRollupsBuilt(ctx)
	must(t, err)
	now, err := to.DomainRollupsBuilt(ctx)
	must(t, err)
	if was.IsZero() {
		t.Fatal("the source never built Domain Rollups, so the case proves nothing")
	}
	sameTime(t, "Domain Rollups counted through", now, was)
}

func testImportSetMerges(t *testing.T, newEngine NewEngine) {
	from, to := newEngine(t), newEngine(t)
	filled(t, from)
	wider := seenASN
	wider.FirstSeen, wider.LastSeen = t0.Add(-time.Hour), t0.Add(time.Hour)
	must(t, to.RecordSeen(ctx, []flowdata.Seen{wider}))
	moveAll(t, from, to)
	for _, set := range flowdata.AllSets { // importing a Set again changes nothing
		var rs []flowdata.Row
		must(t, from.ExportSet(ctx, set, func(b []flowdata.Row) error { rs = append(rs, b...); return nil }))
		must(t, to.ImportSet(ctx, set, stream(rs)))
	}
	got, err := to.SeenOf(ctx, phoneMAC.String(), nil, 0)
	must(t, err)
	eq(t, "first-seen keeps the earliest first and the latest last", got, []flowdata.Seen{wider})
	hs, err := to.SNMPHours(ctx, exporter, "ether1", snmpHour.Hour, snmpHour.Hour.Add(time.Hour))
	must(t, err)
	eq(t, "SNMP hours", hs, []flowdata.SNMPHour{snmpHour})
}

// A copy of an engine that built further moves the marker on, and a stale marker of an old
// copy never holds the newer one back.
func testMarkerLaterWins(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	marker := func(v string) flowdata.Rows {
		return stream([]flowdata.Row{{"domain_rollups_built", v}})
	}
	at := func(h int) time.Time { return time.Date(2026, 11, 18, h, 0, 0, 0, time.UTC) }
	for _, step := range []struct {
		imported time.Time
		want     time.Time
	}{{at(11), at(11)}, {at(10), at(11)}, {at(12), at(12)}, {at(12), at(12)}} {
		must(t, s.ImportSet(ctx, flowdata.SetMarkers, marker(step.imported.Format(time.RFC3339Nano))))
		got, err := s.DomainRollupsBuilt(ctx)
		must(t, err)
		sameTime(t, "Domain Rollups counted through after importing "+step.imported.Format("15:04"), got, step.want)
	}
}

func testDropSets(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	filled(t, s)
	for _, set := range flowdata.AllSets {
		if n, err := s.CountSet(ctx, set); err != nil || n == 0 {
			t.Fatalf("%s holds %d rows (%v) before the drop, so the case proves nothing", set, n, err)
		}
	}
	must(t, s.DropSets(ctx))
	for _, set := range flowdata.AllSets {
		n, err := s.CountSet(ctx, set)
		must(t, err)
		eq(t, string(set)+" after the drop", n, int64(0))
	}
	eq(t, "ASN Owner after the drop", s.ASNName(64496), "")
	built, err := s.DomainRollupsBuilt(ctx)
	must(t, err)
	if !built.IsZero() {
		t.Errorf("Domain Rollups are counted through %v after the drop", built)
	}
	// What was dropped can be written again.
	must(t, s.RecordSeen(ctx, []flowdata.Seen{seenASN}))
	n, err := s.CountSet(ctx, flowdata.SetFirstSeen)
	must(t, err)
	eq(t, "first-seen records after writing again", n, int64(1))
}

func testSums(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	filled(t, s)
	day := t0.Truncate(24 * time.Hour)
	for _, tb := range flowdata.Tables {
		got, err := s.SumDay(ctx, tb, day)
		must(t, err)
		eq(t, string(tb)+" sums as many as its columns", len(got), len(flowdata.SumColumns(tb)))
	}
	got, err := s.SumDay(ctx, flowdata.TableFlows, day)
	must(t, err)
	eq(t, "raw Flows' bytes and packets", got, []float64{1500, 2})
	empty, err := s.SumDay(ctx, flowdata.TableFlows, day.AddDate(0, 0, -40))
	must(t, err)
	eq(t, "an empty day", empty, []float64{0, 0})
	seen, err := s.SumSet(ctx, flowdata.SetFirstSeen)
	must(t, err)
	eq(t, "first-seen times", seen, []float64{float64(t0.Unix()), float64(t0.Unix())})
	marks, err := s.SumSet(ctx, flowdata.SetMarkers)
	must(t, err)
	_, err = s.BuildDomainRollups(ctx, t0.Add(48*time.Hour))
	must(t, err)
	later, err := s.SumSet(ctx, flowdata.SetMarkers)
	must(t, err)
	if len(marks) != 1 || len(later) != 1 || later[0] <= marks[0] {
		t.Errorf("marker times %v, and %v after a later build", marks, later)
	}
}

func testTopState(t *testing.T, newEngine NewEngine) {
	from, to := newEngine(t), newEngine(t)
	filled(t, from)
	day := t0.Truncate(24 * time.Hour)
	states, err := from.TopRemoteState(ctx, day, day.Add(24*time.Hour))
	must(t, err)
	if len(states) == 0 {
		t.Fatal("no Top Remote IPs period is built, so the case proves nothing")
	}
	states[0].Dirty = true
	must(t, to.SetTopRemoteState(ctx, day, day.Add(24*time.Hour), states))
	got, err := to.TopRemoteState(ctx, day, day.Add(24*time.Hour))
	must(t, err)
	sort := func(l []flowdata.TopState) {
		slices.SortFunc(l, func(a, b flowdata.TopState) int {
			if c := a.Period.Compare(b.Period); c != 0 {
				return c
			}
			return strings.Compare(a.Granularity, b.Granularity)
		})
	}
	sort(got)
	sort(states)
	eq(t, "built periods and which are stale", got, states)
	must(t, to.SetTopRemoteState(ctx, day, day.Add(24*time.Hour), nil))
	got, err = to.TopRemoteState(ctx, day, day.Add(24*time.Hour))
	must(t, err)
	eq(t, "periods after setting none", len(got), 0)
}

func testFlowRows(t *testing.T, newEngine NewEngine) {
	fs := append(explorer(), extreme())
	s := load(t, newEngine, fs...)
	var want []flow.Flow
	for _, f := range fs {
		f.PeerASNOrg = "" // names are kept apart from the rows
		f.Received, f.ExportTime, f.Start, f.End = f.Received.UTC(), f.ExportTime.UTC(), f.Start.UTC(), f.End.UTC()
		want = append(want, f)
	}
	var got []flow.Flow
	for _, d := range []time.Time{time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC), midnight} {
		for _, r := range rows(t, s, flowdata.TableFlows, d) {
			got = append(got, flowdata.FlowFromRow(r))
		}
	}
	byBytes := func(a, b flow.Flow) int {
		switch {
		case a.Bytes < b.Bytes:
			return -1
		case a.Bytes > b.Bytes:
			return 1
		}
		return a.End.Compare(b.End)
	}
	slices.SortFunc(got, byBytes)
	slices.SortFunc(want, byBytes)
	if len(got) != len(want) {
		t.Fatalf("%d Flows back, want %d", len(got), len(want))
	}
	for i := range want {
		eq(t, "Flow row", got[i], want[i])
	}
}

// A Flow is in the day it ends in, and Rollup rows in the day of their bucket: the very
// last microsecond of a day and the first of the next are different days.
func testDayBoundaries(t *testing.T, newEngine NewEngine) {
	day1, day2 := midnight.Add(-24*time.Hour), midnight
	last := midnight.Add(-time.Microsecond)
	// The third ends at 09:00 on the 19th in UTC+14, which is 19:00 on the 18th in UTC.
	zone := time.FixedZone("UTC+14", 14*3600)
	local := time.Date(2026, 11, 19, 9, 0, 0, 0, zone)
	s := load(t, newEngine, instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, last, 1), instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, midnight, 2),
		instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, local, 4))
	bytesOn := func(tb flowdata.Table, d time.Time) []float64 {
		var out []float64
		for _, r := range rows(t, s, tb, d) {
			switch v := r[slices.Index(flowdata.Columns(tb), "bytes")].(type) {
			case uint64:
				out = append(out, float64(v))
			}
		}
		slices.Sort(out)
		return out
	}
	eq(t, "Flows of the 18th", bytesOn(flowdata.TableFlows, day1), []float64{1, 4})
	eq(t, "Flows of the 19th", bytesOn(flowdata.TableFlows, day2), []float64{2})
	days, err := s.Days(ctx, flowdata.TableFlows)
	must(t, err)
	eq(t, "days of Flows", days, []time.Time{day1, day2})
	// The same for minute Rollups: 23:59 is the 18th, 00:00 the 19th.
	for d, want := range map[time.Time]float64{day1: 5, day2: 2} {
		tx := sumColumn(t, flowdata.TableRollupMinute, rows(t, s, flowdata.TableRollupMinute, d), "bytes_tx")
		eq(t, "minute Rollups of "+d.Format("2006-01-02"), tx, want)
	}
	n, err := s.CountDay(ctx, flowdata.TableFlows, day1)
	must(t, err)
	eq(t, "count", n, int64(2))
}

func testImportDay(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	day := t0.Truncate(24 * time.Hour)
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{query(t0, "192.168.88.44", "a.example"), query(t0.Add(time.Minute), "192.168.88.44", "b.example")}))
	rs := rows(t, s, flowdata.TableDNS, day)
	// Importing a day that has rows gives it both; in batches too.
	must(t, s.ImportDay(ctx, flowdata.TableDNS, day, func(yield func([]flowdata.Row) error) error {
		for _, r := range rs {
			if err := yield([]flowdata.Row{r}); err != nil {
				return err
			}
		}
		return nil
	}))
	n, err := s.CountDay(ctx, flowdata.TableDNS, day)
	must(t, err)
	eq(t, "count after importing the day onto itself", n, int64(4))
	// Importing into a day that doesn't exist yet makes it, and a day's rows show up in DNS queries.
	next := day.Add(24 * time.Hour)
	moved := slices.Clone(rs)
	for i := range moved {
		moved[i] = slices.Clone(moved[i])
		moved[i][0] = moved[i][0].(time.Time).Add(24 * time.Hour)
	}
	must(t, s.ImportDay(ctx, flowdata.TableDNS, next, stream(moved)))
	days, err := s.Days(ctx, flowdata.TableDNS)
	must(t, err)
	eq(t, "days", days, []time.Time{day, next})
	qs, err := s.DNSQueries(ctx, next, next.Add(24*time.Hour), 10)
	must(t, err)
	eq(t, "queries of the new day", len(qs), 2)
	// An import with nothing in it changes nothing.
	must(t, s.ImportDay(ctx, flowdata.TableDNS, day, stream(nil)))
	n, _ = s.CountDay(ctx, flowdata.TableDNS, day)
	eq(t, "an empty import", n, int64(4))
}

// The count of a day is the same before and after Compact merges its partial rows, so a store
// that is written to can be compared without compacting it first.
func testCountPartial(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	filled(t, s)
	must(t, s.Compact(ctx))
	day := t0.Truncate(24 * time.Hour)
	for _, tb := range []flowdata.Table{flowdata.TableRollupMinute, flowdata.TableRollupHour, flowdata.TableDomainMinute,
		flowdata.TableDomainHour, flowdata.TableIfaceMinute, flowdata.TableIfaceHour} {
		merged := rows(t, s, tb, day)
		if len(merged) == 0 {
			t.Errorf("%s: no rows", tb)
			continue
		}
		must(t, s.ImportDay(ctx, tb, day, stream(merged)))
		n, err := s.CountDay(ctx, tb, day)
		must(t, err)
		eq(t, string(tb)+": every row twice", n, int64(len(merged)))
		must(t, s.Compact(ctx))
		n, err = s.CountDay(ctx, tb, day)
		must(t, err)
		eq(t, string(tb)+": compacted", n, int64(len(merged)))
	}
}

func testReplaceDay(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	filled(t, s)
	day := t0.Truncate(24 * time.Hour)
	for _, tb := range flowdata.Tables {
		before := rows(t, s, tb, day)
		if len(before) == 0 {
			t.Errorf("%s: no rows to replace", tb)
			continue
		}
		// Replacing with the same rows changes nothing; with none, empties the day.
		must(t, s.ReplaceDay(ctx, tb, day, stream(before)))
		n, err := s.CountDay(ctx, tb, day)
		must(t, err)
		eq(t, string(tb)+": replaced with itself", n, int64(len(before)))
		must(t, s.ReplaceDay(ctx, tb, day, stream(nil)))
		n, err = s.CountDay(ctx, tb, day)
		must(t, err)
		eq(t, string(tb)+": replaced with nothing", n, int64(0))
		// Back again, in two batches.
		must(t, s.ReplaceDay(ctx, tb, day, func(yield func([]flowdata.Row) error) error {
			for _, r := range before {
				if err := yield([]flowdata.Row{r}); err != nil {
					return err
				}
			}
			return nil
		}))
		n, _ = s.CountDay(ctx, tb, day)
		eq(t, string(tb)+": replaced with batches", n, int64(len(before)))
	}

	// A stream that fails half way leaves the day as it was: readers see the old day or the new one, never a mix.
	oldRows := rows(t, s, flowdata.TableDNS, day)
	boom := errors.New("source went away")
	err := s.ReplaceDay(ctx, flowdata.TableDNS, day, func(yield func([]flowdata.Row) error) error {
		if err := yield(oldRows[:1]); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("ReplaceDay returned %v, want the stream's error", err)
	}
	eq(t, "DNS Queries after the failed replace", rows(t, s, flowdata.TableDNS, day), oldRows)
	// So does one that its caller cancels half way, as a store move does with a copy that can't
	// succeed any more, and the day can be replaced after it.
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	err = s.ReplaceDay(cctx, flowdata.TableDNS, day, func(yield func([]flowdata.Row) error) error {
		if err := yield(oldRows[:1]); err != nil {
			return err
		}
		cancel()
		return yield(oldRows[1:])
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled ReplaceDay returned %v", err)
	}
	eq(t, "DNS Queries after the cancelled replace", rows(t, s, flowdata.TableDNS, day), oldRows)
	must(t, s.ReplaceDay(ctx, flowdata.TableDNS, day, stream(oldRows)))
	eq(t, "DNS Queries after the replace that followed it", rows(t, s, flowdata.TableDNS, day), oldRows)
	// And the failed import adds nothing that stays.
	err = s.ImportDay(ctx, flowdata.TableDNS, day, func(yield func([]flowdata.Row) error) error {
		if err := yield(oldRows); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("ImportDay returned %v, want the stream's error", err)
	}
	n, _ := s.CountDay(ctx, flowdata.TableDNS, day)
	if n != int64(len(oldRows)) && n != 2*int64(len(oldRows)) {
		t.Errorf("a failed import left %d rows of %d", n, len(oldRows))
	}
}

func testDropDay(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	filled(t, s)
	day := t0.Truncate(24 * time.Hour)
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: day, To: day.Add(24 * time.Hour)})
	must(t, err)
	id := p.Items[0].ID
	if _, err := s.Flow(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, tb := range []flowdata.Table{flowdata.TableDNS, flowdata.TableFlows, flowdata.TableIfaceMinute, flowdata.TableHealthMinute, flowdata.TableDomainMinute, flowdata.TableRollupMinute} {
		dropped, err := s.DropDay(ctx, tb, day)
		must(t, err)
		if !dropped {
			t.Errorf("%s: a day of its own was not dropped", tb)
		}
		n, err := s.CountDay(ctx, tb, day)
		must(t, err)
		eq(t, string(tb)+" rows left", n, int64(0))
		// A table of one day per partition has nothing left to free the second time.
		again, err := s.DropDay(ctx, tb, day)
		must(t, err)
		if again && tb != flowdata.TableHealthMinute {
			t.Errorf("%s: dropping a day twice says it dropped something", tb)
		}
	}
	if _, err := s.Flow(ctx, id); !errors.Is(err, flowdata.ErrNotFound) {
		t.Errorf("a Flow of a dropped day: %v", err)
	}
	after, err := s.Flows(ctx, flowdata.FlowQuery{From: day, To: day.Add(24 * time.Hour)})
	must(t, err)
	eq(t, "Flows after", [2]any{after.Total, after.RawFrom == nil}, [2]any{0, true})
	// Rollups and other days stay: the hour Rollups of the month are a partition longer than a day.
	hosts := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: day, To: day.Add(24 * time.Hour)})
	eq(t, "hour Rollups outlive the minute ones", hosts.TotalBytes, 1500.0)
	// Hour Rollups are one table per month: a day of it frees nothing and its rows stay until
	// the month's last day goes, which takes the whole month.
	before, err := s.CountDay(ctx, flowdata.TableRollupHour, day)
	must(t, err)
	if before == 0 {
		t.Fatal("no hour Rollups to drop")
	}
	dropped, err := s.DropDay(ctx, flowdata.TableRollupHour, day)
	must(t, err)
	if dropped {
		t.Error("a day of the month's hour Rollups freed a partition while other days remain")
	}
	last := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	dropped, err = s.DropDay(ctx, flowdata.TableRollupHour, last)
	must(t, err)
	if !dropped {
		t.Error("the last day of the month did not free the month")
	}
	n, err := s.CountDay(ctx, flowdata.TableRollupHour, day)
	must(t, err)
	eq(t, "hour Rollups of the month", n, int64(0))
	months, err := s.Days(ctx, flowdata.TableRollupHour)
	must(t, err)
	eq(t, "days of hour Rollups", len(months), 0)
	// A day that was never there.
	none, err := s.DropDay(ctx, flowdata.TableDNS, day.Add(100*24*time.Hour))
	must(t, err)
	eq(t, "a day without data", none, false)
}

func testDropRawKeepsTopRemote(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	day := t0.Truncate(24 * time.Hour)
	must(t, s.Write(ctx, []flow.Flow{peerFlow("198.51.100.8", t0.Add(-5*time.Minute), t0.Add(-4*time.Minute), 700)}))
	// Nothing was built, so dropping the raw day builds its Top Remote IPs list first.
	dropped, err := s.DropDay(ctx, flowdata.TableFlows, day)
	must(t, err)
	if !dropped {
		t.Fatal("the raw day was not dropped")
	}
	rs := rows(t, s, flowdata.TableTopRemoteDay, day)
	eq(t, "the day's list", [2]any{len(rs), sumColumn(t, flowdata.TableTopRemoteDay, rs, "bytes_tx")}, [2]any{1, 700.0})
	res, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: day, To: day.Add(24 * time.Hour), Now: t0.Add(100 * 24 * time.Hour)})
	must(t, err)
	if res.Source != flowdata.SourceDay || len(res.Items) != 1 || res.Items[0].RemoteIP != "198.51.100.8" || res.RawFrom != nil {
		t.Errorf("long after: %+v", res)
	}
}

func testSize(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	if n, err := s.Size(ctx); err != nil || n < 0 {
		t.Fatalf("size of an empty engine: %d %v", n, err)
	}
	var fs []flow.Flow
	for i := range 2000 {
		fs = append(fs, instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", uint16(1024+i), t0.Add(time.Duration(i)*time.Second), uint64(i)))
	}
	must(t, s.Write(ctx, fs))
	n, err := s.Size(ctx)
	must(t, err)
	if n <= 0 {
		t.Errorf("size %d with 2000 Flows in it", n)
	}
}
