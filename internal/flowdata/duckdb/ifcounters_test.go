package duckdb

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

func TestInterfaceCounters(t *testing.T) {
	s := open(t)
	wan := series.Interface{Source: "sw1", IfIndex: 1, Name: "ether1", Alias: "WAN", Speed: 1_000_000_000, Up: true}
	sample := func(at time.Time, in uint64) series.InterfaceSample {
		return series.InterfaceSample{Source: "sw1", IfIndex: 1, At: at, Seconds: 60, InOctets: in, OutOctets: in / 10, InErrors: 1}
	}
	// Two polls in one minute's bucket would be odd; one per minute, then a gap.
	if err := s.WriteInterfaces(ctx, t0, []series.Interface{wan}, []series.InterfaceSample{
		sample(t0.Add(30*time.Second), 7_500_000), sample(t0.Add(90*time.Second), 15_000_000),
	}); err != nil {
		t.Fatal(err)
	}
	wan.Up = false
	if err := s.WriteInterfaces(ctx, t0.Add(time.Hour), []series.Interface{wan}, nil); err != nil {
		t.Fatal(err)
	}
	ifs, err := s.SNMPInterfaces(ctx, "sw1")
	if err != nil || len(ifs) != 1 || ifs[0].Up || ifs[0].Alias != "WAN" || !ifs[0].LastSeen.Equal(t0.Add(time.Hour)) {
		t.Errorf("interfaces %+v %v; want the latest state", ifs, err)
	}

	pts, err := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour))
	if err != nil || len(pts) != 2 {
		t.Fatalf("points %+v %v", pts, err)
	}
	if pts[0].InBps != 1_000_000 || pts[1].InBps != 2_000_000 || pts[0].OutBps != 100_000 || pts[0].Coverage != 1 || pts[0].Errors != 1 {
		t.Errorf("points %+v; want 1 and 2 Mbit/s in, 100 kbit/s out, fully covered", pts)
	}
	if err := s.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour)); len(after) != 2 || after[1].InBps != 2_000_000 {
		t.Errorf("after compaction %+v", after)
	}
	day, err := s.InterfaceSeries(ctx, "sw1", 1, t0.Truncate(24*time.Hour), t0.Truncate(24*time.Hour).Add(24*time.Hour))
	if err != nil || len(day) != 1 || day[0].Coverage != 120.0/3600 || day[0].InBps != 22_500_000*8/120.0 {
		t.Errorf("hour points %+v %v", day, err)
	}

	r := flowdata.DefaultRetention()
	r.Minute = 24 * time.Hour
	dropped, err := s.ApplyRetention(ctx, r, t0.Add(3*24*time.Hour), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range dropped {
		found = found || d == "iface_minute_20261118"
		if d == "iface_hour_202611" {
			t.Error("dropped the hour table")
		}
	}
	if !found {
		t.Errorf("dropped %v", dropped)
	}
}

func TestReconciliationHours(t *testing.T) {
	s := open(t)
	h := t0.Truncate(time.Hour)
	// An hour from before the move, in snmp_hours.
	if err := s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: h.Add(-time.Hour), InOctets: 5, Complete: true}); err != nil {
		t.Fatal(err)
	}
	var samples []series.InterfaceSample
	// Polls ending 1 to 60 minutes into the hour cover it; the one ending at 61 begins the next.
	for m := 1; m <= 60; m++ {
		samples = append(samples, series.InterfaceSample{Source: "sw1", IfIndex: 1, At: h.Add(time.Duration(m) * time.Minute), Seconds: 60, InOctets: 100})
	}
	samples = append(samples, series.InterfaceSample{Source: "sw1", IfIndex: 1, At: h.Add(time.Hour + time.Minute), Seconds: 60, InOctets: 7})
	if err := s.WriteInterfaces(ctx, t0, []series.Interface{{Source: "sw1", IfIndex: 1, Name: "ether1"}}, samples); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReconciliationHours(ctx, "sw1", exporter, "ether1", h.Add(-2*time.Hour), h.Add(2*time.Hour))
	if err != nil || len(got) != 3 {
		t.Fatalf("hours %+v %v", got, err)
	}
	if got[0].InOctets != 5 || !got[0].Complete || got[1].InOctets != 6000 || !got[1].Complete || got[2].InOctets != 7 || got[2].Complete {
		t.Errorf("hours %+v; want the old hour, a complete hour of 6000 bytes, and a barely begun one", got)
	}
}

// A poll's traffic is filed in the minute its interval mostly covered, where Flow Rollups
// file the same traffic, not in the minute the poll ended.
func TestSampleBucketIsIntervalMiddle(t *testing.T) {
	s := open(t)
	m := t0.Truncate(time.Hour)
	if err := s.WriteInterfaces(ctx, t0, nil, []series.InterfaceSample{
		{Source: "sw1", IfIndex: 1, At: m.Add(time.Minute + 5*time.Second), Seconds: 60, InOctets: 600}, // 12:00:05–12:01:05
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.InterfaceSeries(ctx, "sw1", 1, m, m.Add(time.Hour))
	if err != nil || len(got) != 1 || !got[0].T.Equal(m) {
		t.Errorf("points %+v %v; want the traffic in the poll's first minute", got, err)
	}
}

func TestInterfacesNow(t *testing.T) {
	s := open(t)
	if err := s.WriteInterfaces(ctx, t0, nil, []series.InterfaceSample{
		{Source: "sw1", IfIndex: 1, At: t0.Add(-2 * time.Minute), Seconds: 60, InOctets: 7_500_000, InErrors: 2},
		{Source: "sw1", IfIndex: 1, At: t0.Add(-time.Minute), Seconds: 60, InOctets: 15_000_000, OutDiscards: 3},
		{Source: "sw1", IfIndex: 1, At: t0.Add(-2 * time.Hour), Seconds: 60, InErrors: 100}, // outside the hour
		{Source: "sw2", IfIndex: 1, At: t0.Add(-time.Minute), Seconds: 60, InOctets: 1},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.InterfacesNow(ctx, "sw1", t0)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	n := got[1]
	// The poll ending a minute ago counted the minute before it.
	if !n.At.Equal(t0.Add(-2*time.Minute)) || n.InBps != 2_000_000 || n.HourErrors != 2 || n.HourDiscards != 3 {
		t.Errorf("now %+v; want the latest minute's 2 Mbit/s and the hour's 2 errors and 3 discards", n)
	}
}

func TestInterfacePeaks(t *testing.T) {
	s := open(t)
	hour := t0.Truncate(time.Hour)
	sample := func(idx uint32, minute int, bits uint64) series.InterfaceSample {
		// 60 s covered, so bits/60 is the minute's rate.
		return series.InterfaceSample{Source: "sw1", IfIndex: idx, At: hour.Add(time.Duration(minute)*time.Minute + 30*time.Second), Seconds: 60, InOctets: bits / 8, OutOctets: bits / 16}
	}
	if err := s.WriteInterfaces(ctx, t0, nil, []series.InterfaceSample{
		// Both spike in minute 10: the peak is their sum. Interface 1 spikes alone, higher, in minute 20.
		sample(1, 10, 6_000_000_000), sample(2, 10, 3_000_000_000),
		sample(1, 20, 7_200_000_000), sample(2, 20, 600_000_000),
		sample(1, 30, 60_000_000), sample(3, 10, 60_000_000_000), // interface 3 is not asked for
		sample(1, 70, 1_200_000_000), // next hour
	}); err != nil {
		t.Fatal(err)
	}
	// A second row for a minute, as before compaction, sums into it.
	if err := s.WriteInterfaces(ctx, t0, nil, []series.InterfaceSample{{
		Source: "sw1", IfIndex: 2, At: hour.Add(10*time.Minute + 45*time.Second), Seconds: 0, InOctets: 0,
	}}); err != nil {
		t.Fatal(err)
	}
	refs := []flowdata.InterfaceRef{{Source: "sw1", IfIndex: 1}, {Source: "sw1", IfIndex: 2}}
	got, err := s.InterfacePeaks(ctx, refs, hour, hour.Add(3*time.Hour), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Minute 10: 100 Mbit/s + 50 Mbit/s in; minute 20: 120 + 10 = 130.
	if len(got) != 2 || !got[0].T.Equal(hour) || got[0].InBps != 150_000_000 || got[0].OutBps != 150_000_000/2 ||
		!got[1].T.Equal(hour.Add(time.Hour)) || got[1].InBps != 20_000_000 {
		t.Errorf("peaks %+v; want 150 Mbit/s in the first hour (minute 10's sum) and 20 Mbit/s in the second", got)
	}
	if _, err := s.InterfacePeaks(ctx, refs, hour, hour.Add(time.Hour), time.Minute); err == nil {
		t.Error("a one-minute step has no busier minute to find")
	}
}
