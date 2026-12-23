package flowdatatest

import (
	"math"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

var interfaceCases = []testCase{
	{"InterfaceSeries", testInterfaceSeries},
	{"InterfaceSeriesReadsHoursWhereTheMinutesAreGone", testInterfaceSeriesKept},
	{"InterfaceCountersAtTheUnsignedLimit", testInterfaceUnsigned},
	{"InterfaceRatesAreNotRounded", testInterfaceRates},
	{"InterfaceSampleBucketIsTheIntervalMiddle", testInterfaceBucket},
	{"InterfacesNow", testInterfacesNow},
	{"InterfacePeaks", testInterfacePeaks},
	{"InterfacePeaksCountTheFirstBucketFromItsStart", testInterfacePeaksFirstBucket},
	{"SNMPHoursAddUp", testSNMPHours},
	{"ReconciliationHours", testReconciliation},
	{"FlowBytesByInterface", testFlowBytesByInterface},
}

func sample(source string, idx uint32, when time.Time, seconds float64, in uint64) series.InterfaceSample {
	return series.InterfaceSample{Source: source, IfIndex: idx, At: when, Seconds: seconds, InOctets: in}
}

func testInterfaceSeries(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	// Two polls a minute apart, each covering 60 s: 7.5 MB and 15 MB in, a tenth of that out, one error each.
	a := sample("sw1", 1, t0.Add(30*time.Second), 60, 7_500_000)
	b := sample("sw1", 1, t0.Add(90*time.Second), 60, 15_000_000)
	a.OutOctets, b.OutOctets, a.InErrors, b.InErrors, b.OutDiscards = 750_000, 1_500_000, 1, 1, 3
	// Another interface and another source stay apart.
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{a, b, sample("sw1", 2, a.At, 60, 999), sample("sw2", 1, a.At, 60, 999)}))

	pts, _, err := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour))
	must(t, err)
	eq(t, "points", pts, []flowdata.InterfacePoint{
		{T: t0, InBps: 1_000_000, OutBps: 100_000, InOctets: 7_500_000, OutOctets: 750_000, Errors: 1, Coverage: 1},
		{T: t0.Add(time.Minute), InBps: 2_000_000, OutBps: 200_000, InOctets: 15_000_000, OutOctets: 1_500_000, Errors: 1, Discards: 3, Coverage: 1},
	})
	must(t, s.Compact(ctx))
	after, _, err := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour))
	must(t, err)
	eq(t, "after Compact", after, pts)

	// A day or more comes from hours: both polls in one point that 120 of 3600 s cover.
	day := t0.Truncate(24 * time.Hour)
	hours, _, err := s.InterfaceSeries(ctx, "sw1", 1, day, day.Add(24*time.Hour))
	must(t, err)
	if len(hours) != 1 || !hours[0].T.Equal(t0) || hours[0].InOctets != 22_500_000 || !near(hours[0].Coverage, 120.0/3600) ||
		!near(hours[0].InBps, bps(22_500_000, 120)) || hours[0].Errors != 2 {
		t.Errorf("hour points %+v", hours)
	}
	none, _, err := s.InterfaceSeries(ctx, "sw1", 9, t0, t0.Add(time.Hour))
	must(t, err)
	eq(t, "an interface without counters", len(none), 0)
}

func testInterfaceSeriesKept(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	day := t0.Truncate(24 * time.Hour)
	next := t0.Add(24 * time.Hour)
	var polls []series.InterfaceSample
	for m := range 60 {
		for _, hour := range []time.Time{t0, next} {
			polls = append(polls, sample("sw1", 1, hour.Add(time.Duration(m+1)*time.Minute), 60, 1000))
		}
	}
	must(t, s.WriteInterfaceSamples(ctx, polls))
	ask := func(what string, from, to time.Time, points int, step time.Duration, octets float64) {
		t.Helper()
		pts, got, err := s.InterfaceSeries(ctx, "sw1", 1, from, to)
		must(t, err)
		var sum float64
		for _, p := range pts {
			sum += p.InOctets
			if !near(p.Coverage, 1) {
				t.Errorf("%s: %v is covered %v", what, p.T, p.Coverage)
			}
		}
		eq(t, what, [3]any{len(pts), got, sum}, [3]any{points, step, octets})
	}
	hour := func(what string, points int, step time.Duration) {
		t.Helper()
		ask(what, t0.Add(-time.Hour), t0.Add(2*time.Hour), points, step, 60_000)
	}
	hour("minutes kept", 60, time.Minute)
	drop(t, s, day, flowdata.TableIfaceMinute)
	hour("minutes gone", 1, time.Hour)
	ask("a range over both days", t0.Add(4*time.Hour), next.Add(time.Hour), 1, time.Hour, 60_000)
	ask("the next day", next, next.Add(time.Hour), 60, time.Minute, 60_000)
	ask("a day before any poll", t0.Add(-48*time.Hour), t0.Add(-47*time.Hour), 0, time.Minute, 0)
}

// Counters are unsigned 64-bit: half the range is more than a signed engine can hold.
func testInterfaceUnsigned(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	big := series.InterfaceSample{Source: "sw1", IfIndex: 1, At: t0.Add(30 * time.Second), Seconds: 60,
		InOctets: 1<<63 + 4, OutOctets: math.MaxUint64, InErrors: 1 << 63, OutErrors: 5, InDiscards: math.MaxUint64 - 1, OutDiscards: 1}
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{big}))
	pts, _, err := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour))
	must(t, err)
	if len(pts) != 1 {
		t.Fatalf("points %+v", pts)
	}
	p := pts[0]
	if !near(p.InOctets, float64(uint64(1<<63+4))) || !near(p.OutOctets, float64(uint64(math.MaxUint64))) ||
		!near(p.InBps, bps(float64(uint64(1<<63+4)), 60)) || !near(p.OutBps, bps(float64(uint64(math.MaxUint64)), 60)) {
		t.Errorf("octets %v %v, rates %v %v", p.InOctets, p.OutOctets, p.InBps, p.OutBps)
	}
	if p.Errors != 1<<63+5 || p.Discards != math.MaxUint64 {
		t.Errorf("errors %d discards %d, want %d and %d", p.Errors, p.Discards, uint64(1<<63+5), uint64(math.MaxUint64))
	}
	// The same counters as SNMP hours come back exactly.
	h := flowdata.SNMPHour{Hour: t0.Truncate(time.Hour), InOctets: 1<<63 + 4, OutOctets: 1 << 62, InPackets: math.MaxUint32 + 1, Complete: true}
	must(t, s.AddSNMPDelta(ctx, exporter, "ether1", h))
	got, err := s.SNMPHours(ctx, exporter, "ether1", h.Hour, h.Hour.Add(time.Hour))
	must(t, err)
	eq(t, "SNMP hour", got, []flowdata.SNMPHour{h})
}

// A rate is octets over the seconds polling covered: 100 octets in 7 s is 114.29 bit/s, not 114 or 112.
func testInterfaceRates(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{sample("sw1", 1, t0.Add(30*time.Second), 7, 100)}))
	pts, _, err := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour))
	must(t, err)
	if len(pts) != 1 || !near(pts[0].InBps, 800.0/7) || !near(pts[0].Coverage, 7.0/60) {
		t.Errorf("points %+v, want %v bit/s over %v of the minute", pts, 800.0/7, 7.0/60)
	}
}

// A poll's traffic is filed in the minute its interval mostly covered, where Flow Rollups
// file the same traffic, not in the minute the poll ended.
func testInterfaceBucket(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	m := t0.Truncate(time.Hour)
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{sample("sw1", 1, m.Add(time.Minute+5*time.Second), 60, 600)})) // 12:00:05 to 12:01:05
	got, _, err := s.InterfaceSeries(ctx, "sw1", 1, m, m.Add(time.Hour))
	must(t, err)
	if len(got) != 1 || !got[0].T.Equal(m) {
		t.Errorf("points %+v; want the traffic in the poll's first minute", got)
	}
}

func testInterfacesNow(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	a, b := sample("sw1", 1, t0.Add(-2*time.Minute), 60, 7_500_000), sample("sw1", 1, t0.Add(-time.Minute), 60, 15_000_000)
	a.InErrors, b.OutDiscards = 2, 3
	old := sample("sw1", 1, t0.Add(-2*time.Hour), 60, 0)
	old.InErrors = 100 // outside the hour
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{a, b, old, sample("sw1", 2, t0.Add(-time.Minute), 60, 600), sample("sw2", 1, t0.Add(-time.Minute), 60, 1)}))
	got, err := s.InterfacesNow(ctx, "sw1", t0)
	must(t, err)
	eq(t, "interfaces", len(got), 2)
	n := got[1]
	// The poll ending a minute ago counted the minute before it, which is the latest minute.
	if n.IfIndex != 1 || !n.At.Equal(t0.Add(-2*time.Minute)) || n.InBps != 2_000_000 || n.HourErrors != 2 || n.HourDiscards != 3 {
		t.Errorf("now %+v; want the latest minute's 2 Mbit/s and the hour's 2 errors and 3 discards", n)
	}
	eq(t, "a quiet interface", got[2].InBps, 80.0)
	none, err := s.InterfacesNow(ctx, "sw3", t0)
	must(t, err)
	eq(t, "an unknown source", len(none), 0)
}

func testInterfacePeaks(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	hour := t0.Truncate(time.Hour)
	sm := func(idx uint32, minute int, bits uint64) series.InterfaceSample {
		// 60 s covered, so bits/60 is the minute's rate.
		return series.InterfaceSample{Source: "sw1", IfIndex: idx, At: hour.Add(time.Duration(minute)*time.Minute + 30*time.Second), Seconds: 60, InOctets: bits / 8, OutOctets: bits / 16}
	}
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{
		// Both spike in minute 10: the peak is their sum. Interface 1 spikes alone, higher, in minute 20.
		sm(1, 10, 6_000_000_000), sm(2, 10, 3_000_000_000),
		sm(1, 20, 7_200_000_000), sm(2, 20, 600_000_000),
		sm(1, 30, 60_000_000), sm(3, 10, 60_000_000_000), // interface 3 is not asked for
		sm(1, 70, 1_200_000_000), // next hour
	}))
	refs := []flowdata.InterfaceRef{{Source: "sw1", IfIndex: 1}, {Source: "sw1", IfIndex: 2}}
	got, err := s.InterfacePeaks(ctx, refs, hour, hour.Add(3*time.Hour), time.Hour)
	must(t, err)
	// Minute 10: 100 + 50 Mbit/s in; minute 20: 120 + 10 = 130. The second hour has 20 Mbit/s.
	eq(t, "peaks", got, []flowdata.InterfacePeak{{T: hour, InBps: 150_000_000, OutBps: 75_000_000}, {T: hour.Add(time.Hour), InBps: 20_000_000, OutBps: 10_000_000}})
	if _, err := s.InterfacePeaks(ctx, refs, hour, hour.Add(time.Hour), time.Minute); err == nil {
		t.Error("a one-minute step has no busier minute to find")
	}
}

func testSNMPHours(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	hour := t0.Truncate(time.Hour)
	must(t, s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: hour, InOctets: 100, OutOctets: 10, InPackets: 2, OutPackets: 1, Complete: true}))
	// A delta anywhere in the hour adds to it.
	must(t, s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: hour.Add(30 * time.Minute), InOctets: 50, Complete: true}))
	must(t, s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: hour.Add(time.Hour), InOctets: 7}))
	must(t, s.AddSNMPDelta(ctx, exporter, "ether2", flowdata.SNMPHour{Hour: hour, InOctets: 999, Complete: true}))
	must(t, s.AddSNMPDelta(ctx, exporter2, "ether1", flowdata.SNMPHour{Hour: hour, InOctets: 998, Complete: true}))
	hs, err := s.SNMPHours(ctx, exporter, "ether1", hour, hour.Add(2*time.Hour))
	must(t, err)
	eq(t, "hours", hs, []flowdata.SNMPHour{
		{Hour: hour, InOctets: 150, OutOctets: 10, InPackets: 2, OutPackets: 1, Complete: true},
		{Hour: hour.Add(time.Hour), InOctets: 7},
	})
	later, err := s.SNMPHours(ctx, exporter, "ether1", hour.Add(time.Hour), hour.Add(2*time.Hour))
	must(t, err)
	eq(t, "the range starts at its hour", len(later), 1)
}

func testReconciliation(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	h := t0.Truncate(time.Hour)
	// An hour from before the move, in SNMP hours.
	must(t, s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: h.Add(-time.Hour), InOctets: 5, Complete: true}))
	var samples []series.InterfaceSample
	// Polls ending 1 to 60 minutes into the hour cover it; the one ending at 61 begins the next.
	for m := 1; m <= 60; m++ {
		samples = append(samples, sample("sw1", 1, h.Add(time.Duration(m)*time.Minute), 60, 100))
	}
	samples = append(samples, sample("sw1", 1, h.Add(time.Hour+time.Minute), 60, 7))
	must(t, s.WriteInterfaceSamples(ctx, samples))
	got, err := s.ReconciliationHours(ctx, "sw1", exporter, "ether1", []uint32{1}, h.Add(-2*time.Hour), h.Add(2*time.Hour))
	must(t, err)
	eq(t, "hours", got, []flowdata.SNMPHour{
		{Hour: h.Add(-time.Hour), InOctets: 5, Complete: true},
		{Hour: h, InOctets: 6000, Complete: true},
		{Hour: h.Add(time.Hour), InOctets: 7},
	})
	// The numbers the caller read from state decide which counters are the interface's.
	other, err := s.ReconciliationHours(ctx, "sw1", exporter, "ether1", []uint32{2}, h, h.Add(time.Hour))
	must(t, err)
	eq(t, "another number", len(other), 0)
	none, err := s.ReconciliationHours(ctx, "sw1", exporter, "ether1", nil, h, h.Add(time.Hour))
	must(t, err)
	eq(t, "no numbers", len(none), 0)
}

func testFlowBytesByInterface(t *testing.T, newEngine NewEngine) {
	in := instant(flow.DirectionInbound, "192.168.88.44", "198.51.100.1", 443, t0, 4000)
	in.IngressInterface, in.EgressInterface = 1, 2
	out := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0.Add(30*time.Minute), 1000)
	out.IngressInterface, out.EgressInterface = 2, 1
	next := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0.Add(90*time.Minute), 300)
	next.IngressInterface, next.EgressInterface = 1, 3
	s := load(t, newEngine, in, out, next)
	got, err := s.FlowBytesByInterface(ctx, exporter, 1, t0, t0.Add(3*time.Hour))
	must(t, err)
	byHour := map[time.Time]flowdata.InterfaceHour{}
	for h, v := range got {
		byHour[h.UTC()] = v
	}
	eq(t, "by hour", byHour, map[time.Time]flowdata.InterfaceHour{
		t0:                {Hour: t0, InBytes: 4000, OutBytes: 1000},
		t0.Add(time.Hour): {Hour: t0.Add(time.Hour), InBytes: 300},
	})
	none, err := s.FlowBytesByInterface(ctx, exporter2, 1, t0, t0.Add(3*time.Hour))
	must(t, err)
	eq(t, "another exporter", len(none), 0)
}

// A step bucket that starts before from counts its minutes from its start, even when that
// is on an earlier day than from.
func testInterfacePeaksFirstBucket(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	step := 7 * 24 * time.Hour
	from := t0 // a Wednesday: the week's bucket began on the Monday before
	before := from.Add(-30 * time.Hour)
	must(t, s.WriteInterfaceSamples(ctx, []series.InterfaceSample{
		{Source: "sw1", IfIndex: 1, At: before, Seconds: 60, InOctets: 7_500_000},
		{Source: "sw1", IfIndex: 1, At: from.Add(time.Hour), Seconds: 60, InOctets: 3_750_000},
	}))
	got, err := s.InterfacePeaks(ctx, []flowdata.InterfaceRef{{Source: "sw1", IfIndex: 1}}, from, from.Add(24*time.Hour), step)
	must(t, err)
	if len(got) != 1 || got[0].InBps != 1_000_000 || got[0].T.Weekday() != time.Monday {
		t.Errorf("peaks %+v; want the Monday bucket's 1 Mbit/s from the earlier day", got)
	}
}
