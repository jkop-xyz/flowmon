package flowdatatest

import (
	"errors"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var bandwidthCases = []testCase{
	{"BandwidthSpreadsBytesOverDuration", testBandwidthSpread},
	{"BandwidthDividesBytesWithoutRoundingThem", testBandwidthFractions},
	{"BandwidthClipsToRange", testBandwidthClip},
	{"BandwidthExporterFilter", testBandwidthExporter},
	{"BandwidthCountsEstimatesOfSampledFlows", testBandwidthSampled},
	{"BandwidthAcrossMidnight", testBandwidthMidnight},
	{"BandwidthLeavesOutFlowsThatEndDaysLater", testBandwidthEndsDaysLater},
	{"BandwidthPicksTheCoarsestStore", testBandwidthSource},
	{"BandwidthOfNothingIsZeroes", testBandwidthEmpty},
	{"BandwidthRangeErrors", testBandwidthRange},
}

// bps is Network Totals in bits per second: bytes over seconds.
func bps(bytes float64, seconds float64) float64 { return bytes * 8 / seconds }

func testBandwidthSpread(t *testing.T, newEngine NewEngine) {
	local, peer := "192.168.88.44", "198.51.100.1"
	uncounted := at(flow.DirectionUncounted, local, peer, 443, t0, t0.Add(60*time.Second), 12345)
	s := load(t, newEngine,
		// 60 s of 6,000,000 bytes is 100 kB/s: 800 kbit/s in each 10 s bucket for six buckets.
		at(flow.DirectionOutbound, local, peer, 443, t0, t0.Add(60*time.Second), 6_000_000),
		// No duration: all its bytes belong to the bucket of its end.
		instant(flow.DirectionInbound, local, peer, 443, t0.Add(30*time.Second), 1000),
		// Transit and Uncounted Flows are in no total.
		at(flow.DirectionTransit, local, peer, 443, t0, t0.Add(60*time.Second), 999_999),
		uncounted,
		// Internal: sent to a Local Host, counted once.
		at(flow.DirectionInternal, local, "192.168.88.20", 22, t0.Add(60*time.Second), t0.Add(120*time.Second), 1200),
	)
	q := flowdata.BandwidthQuery{From: t0, To: t0.Add(2 * time.Minute), MaxPoints: 12}
	res, err := s.Bandwidth(ctx, q)
	must(t, err)
	eq(t, "step", res.Step, 10*time.Second)
	eq(t, "stepSeconds", res.StepS, 10.0)
	eq(t, "source", res.Source, flowdata.SourceRaw)
	sameTime(t, "from", res.From, t0)
	sameTime(t, "to", res.To, t0.Add(2*time.Minute))
	eq(t, "points", len(res.Points), 12)
	for i, p := range res.Points {
		sameTime(t, "bucket start", p.Time, t0.Add(time.Duration(i)*10*time.Second))
		wantOut, wantIn, wantInternal := 0.0, 0.0, 0.0
		if i < 6 {
			wantOut = 800_000
		} else {
			wantInternal = bps(1200.0/6, 10) // 1200 bytes over the last six buckets: 200 per bucket
		}
		if i == 3 {
			wantIn = bps(1000, 10) // 800
		}
		if !near(p.OutboundBps, wantOut) || !near(p.InboundBps, wantIn) || !near(p.InternalBps, wantInternal) || p.EstimatedBps != 0 {
			t.Errorf("bucket %d: out %v in %v internal %v estimated %v, want %v %v %v 0", i, p.OutboundBps, p.InboundBps, p.InternalBps, p.EstimatedBps, wantOut, wantIn, wantInternal)
		}
	}
	eq(t, "estimated bytes", res.EstimatedBytes, 0.0)

	// The same instants asked for in another zone are the same answer.
	zone := time.FixedZone("UTC-11", -11*3600)
	q.From, q.To = q.From.In(zone), q.To.In(zone)
	other, err := s.Bandwidth(ctx, q)
	must(t, err)
	eq(t, "same range in another zone", other, res)
}

// Integer division would give 33 and 66 bytes here, and every rate after it would be off.
func testBandwidthFractions(t *testing.T, newEngine NewEngine) {
	// 3 s from 9 s to 12 s: 1 s falls in the first 10 s bucket and 2 s in the second.
	s := load(t, newEngine, outbound(t0.Add(9*time.Second), t0.Add(12*time.Second), 100))
	res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0, To: t0.Add(20 * time.Second), MaxPoints: 2})
	must(t, err)
	eq(t, "points", len(res.Points), 2)
	if want := bps(100.0/3, 10); !near(res.Points[0].OutboundBps, want) {
		t.Errorf("first bucket %v, want %v (33.33 bytes)", res.Points[0].OutboundBps, want)
	}
	if want := bps(200.0/3, 10); !near(res.Points[1].OutboundBps, want) {
		t.Errorf("second bucket %v, want %v (66.67 bytes)", res.Points[1].OutboundBps, want)
	}
}

func testBandwidthClip(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, outbound(t0, t0.Add(100*time.Second), 1_000_000))
	res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0.Add(50 * time.Second), To: t0.Add(60 * time.Second), MaxPoints: 1})
	must(t, err)
	// 10 of the 100 seconds fall in range: 100,000 bytes over 10 s.
	if len(res.Points) != 1 || !near(res.Points[0].OutboundBps, 80_000) {
		t.Errorf("points %+v", res.Points)
	}
}

func testBandwidthExporter(t *testing.T, newEngine NewEngine) {
	other := outbound(t0, t0.Add(10*time.Second), 5000)
	other.Exporter = exporter2
	s := load(t, newEngine, outbound(t0, t0.Add(10*time.Second), 1000), other)
	for _, c := range []struct {
		exporter string
		bytes    float64
	}{{"192.0.2.1", 1000}, {"192.0.2.2", 5000}, {"192.0.2.9", 0}, {"", 6000}} {
		q := flowdata.BandwidthQuery{From: t0, To: t0.Add(10 * time.Second), MaxPoints: 1}
		if c.exporter != "" {
			q.Exporter = addr(c.exporter)
		}
		res, err := s.Bandwidth(ctx, q)
		must(t, err)
		if len(res.Points) != 1 || !near(res.Points[0].OutboundBps, bps(c.bytes, 10)) {
			t.Errorf("exporter %q: %+v, want %v bytes", c.exporter, res.Points, c.bytes)
		}
	}
	// The same through Rollups.
	res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0.Add(-12 * time.Hour), To: t0.Add(12 * time.Hour), Exporter: exporter2})
	must(t, err)
	var total float64
	for _, p := range res.Points {
		total += p.OutboundBps * res.StepS / 8
	}
	if res.Source == flowdata.SourceRaw || !near(total, 5000) {
		t.Errorf("exporter 2 from %s: %v bytes", res.Source, total)
	}
}

func testBandwidthSampled(t *testing.T, newEngine NewEngine) {
	sampled := func(rate uint32, bytes uint64) flow.Flow {
		f := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, bytes)
		f.SamplingRate = rate
		return f
	}
	// Rate 100 means the bytes are an estimate already scaled up; rate 1 means every packet was counted.
	s := load(t, newEngine, sampled(100, 100_000), sampled(1, 500), sampled(0, 70))
	for name, q := range map[string]flowdata.BandwidthQuery{
		"raw":    {From: t0.Add(-30 * time.Minute), To: t0.Add(30 * time.Minute)},
		"minute": {From: t0.Add(-12 * time.Hour), To: t0.Add(12 * time.Hour)},
	} {
		res, err := s.Bandwidth(ctx, q)
		must(t, err)
		var est, out float64
		for _, p := range res.Points {
			est += p.EstimatedBps * res.StepS / 8
			out += p.OutboundBps * res.StepS / 8
		}
		if (name == "raw") != (res.Source == flowdata.SourceRaw) || !near(res.EstimatedBytes, 100_000) || !near(est, 100_000) || !near(out, 100_570) {
			t.Errorf("%s (%s): estimated %v (%v in points) of %v, want 100000 of 100570", name, res.Source, res.EstimatedBytes, est, out)
		}
	}
}

// A Flow over midnight lands in both days' tables, and a range over midnight reads both.
func testBandwidthMidnight(t *testing.T, newEngine NewEngine) {
	// 23:59:00 to 00:01:00, 1,200,000 bytes: 10 kB/s, half in each day.
	s := load(t, newEngine, outbound(midnight.Add(-time.Minute), midnight.Add(time.Minute), 1_200_000))

	raw, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: midnight.Add(-2 * time.Minute), To: midnight.Add(2 * time.Minute), MaxPoints: 24})
	must(t, err)
	eq(t, "raw step", raw.Step, 10*time.Second)
	eq(t, "raw points", len(raw.Points), 24)
	for i, p := range raw.Points {
		want := 0.0
		if i >= 6 && i < 18 { // 23:59:00 to 00:01:00
			want = 80_000
		}
		if !near(p.OutboundBps, want) {
			t.Errorf("raw bucket %d (%v): %v bps, want %v", i, p.Time, p.OutboundBps, want)
		}
	}

	// 24 h in 5-minute steps from minute Rollups: the two halves are in different buckets.
	min, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: midnight.Add(-12 * time.Hour), To: midnight.Add(12 * time.Hour)})
	must(t, err)
	eq(t, "minute source", min.Source, flowdata.SourceMinute)
	eq(t, "minute step", min.Step, 5*time.Minute)
	for _, p := range min.Points {
		want := 0.0
		if p.Time.Equal(midnight.Add(-5*time.Minute)) || p.Time.Equal(midnight) {
			want = bps(600_000, 300)
		}
		if !near(p.OutboundBps, want) {
			t.Errorf("minute bucket %v: %v bps, want %v", p.Time, p.OutboundBps, want)
		}
	}

	// A month in 3-hour steps from hour Rollups: 23:00 and 00:00 are in different buckets.
	month, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)})
	must(t, err)
	eq(t, "hour source", month.Source, flowdata.SourceHour)
	eq(t, "hour step", month.Step, 3*time.Hour)
	for _, p := range month.Points {
		want := 0.0
		if p.Time.Equal(midnight.Add(-3*time.Hour)) || p.Time.Equal(midnight) {
			want = bps(600_000, 3*3600)
		}
		if !near(p.OutboundBps, want) {
			t.Errorf("hour bucket %v: %v bps, want %v", p.Time, p.OutboundBps, want)
		}
	}
}

func testBandwidthSource(t *testing.T, newEngine NewEngine) {
	// 10 minutes of 6,000,000 bytes and one Internal Flow of 1000 bytes, asked for over
	// ranges whose step needs raw Flows, minute Rollups and hour Rollups.
	s := load(t, newEngine,
		outbound(t0, t0.Add(10*time.Minute), 6_000_000),
		internal(t0, t0, 1000))
	for _, c := range []struct {
		rng  time.Duration
		want flowdata.Source
	}{{time.Hour, flowdata.SourceRaw}, {24 * time.Hour, flowdata.SourceMinute}, {30 * 24 * time.Hour, flowdata.SourceHour}} {
		from := t0.Add(-time.Minute)
		res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: from, To: from.Add(c.rng)})
		must(t, err)
		var out, internal float64
		for _, p := range res.Points {
			out += p.OutboundBps * res.StepS / 8
			internal += p.InternalBps * res.StepS / 8
		}
		if res.Source != c.want || !near(out, 6_000_000) || !near(internal, 1000) {
			t.Errorf("%v: from %s, out %.1f internal %.1f; want %s, 6000000 and 1000", c.rng, res.Source, out, internal, c.want)
		}
	}
	// Compaction changes no answer.
	before, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0.Add(-12 * time.Hour), To: t0.Add(12 * time.Hour)})
	must(t, err)
	must(t, s.Compact(ctx))
	after, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0.Add(-12 * time.Hour), To: t0.Add(12 * time.Hour)})
	must(t, err)
	for i := range before.Points {
		if !near(before.Points[i].OutboundBps, after.Points[i].OutboundBps) || !near(before.Points[i].InternalBps, after.Points[i].InternalBps) {
			t.Errorf("bucket %v changed by Compact: %+v → %+v", before.Points[i].Time, before.Points[i], after.Points[i])
		}
	}
}

func testBandwidthEmpty(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	for _, c := range []struct {
		rng    time.Duration
		points int
		source flowdata.Source
	}{{time.Hour, 240, flowdata.SourceRaw}, {7 * 24 * time.Hour, 168, flowdata.SourceHour}} {
		res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0, To: t0.Add(c.rng)})
		must(t, err)
		if res.Source != c.source || len(res.Points) != c.points {
			t.Errorf("%v: %s with %d points, want %s with %d", c.rng, res.Source, len(res.Points), c.source, c.points)
		}
		for _, p := range res.Points {
			if p.InboundBps != 0 || p.OutboundBps != 0 || p.InternalBps != 0 || p.EstimatedBps != 0 {
				t.Fatalf("traffic in an empty store: %+v", p)
			}
		}
	}
}

func testBandwidthRange(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	for name, q := range map[string]flowdata.BandwidthQuery{
		"empty":        {From: t0, To: t0},
		"backwards":    {From: t0, To: t0.Add(-time.Minute)},
		"over a limit": {From: t0, To: t0.Add(800 * 24 * time.Hour)},
	} {
		if _, err := s.Bandwidth(ctx, q); !errors.Is(err, flowdata.ErrInvalidRange) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Flows are filed by end time and a query looks one hour past its end for Flows that
// ended after it, so a Flow that ends in a later day is in no answer for a window before it.
func testBandwidthEndsDaysLater(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine,
		outbound(midnight.Add(-150*time.Minute), midnight.Add(30*time.Hour), 1_000_000),
		outbound(midnight.Add(-150*time.Minute), midnight.Add(-140*time.Minute), 600_000),
	)
	res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: midnight.Add(-3 * time.Hour), To: midnight.Add(-2 * time.Hour), MaxPoints: 360})
	must(t, err)
	var bytes float64
	for _, p := range res.Points {
		bytes += p.OutboundBps * res.Step.Seconds() / 8
	}
	if !near(bytes, 600_000) {
		t.Errorf("%v bytes counted, want only the Flow that ended in the window's day (600000)", bytes)
	}
}
