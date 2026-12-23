package flowdatatest

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// Which Table answers a range depends on its length and on what is still kept.
var keptCases = []testCase{
	{"AWindowReadsTheFinestTableThatStillHoldsIt", testKeptTables},
	{"AWindowAcrossTheEdgeOfRetentionReadsOneTable", testKeptEdge},
	{"AWindowFromBeforeTheFirstFlowStaysFine", testKeptNewInstall},
	{"ADayWithoutFlowsStaysFine", testKeptGap},
	{"AnyRangeCountsTheTrafficInIt", testKeptRandom},
}

// answer is what a read said it used, how many bytes it found and how wide its buckets are.
type answer struct {
	Source flowdata.Source
	Bytes  float64
	Step   time.Duration
}

// answers asks every read that chooses between Tables about [from, to).
func answers(t *testing.T, s flowdata.Store, from, to time.Time) map[string]answer {
	t.Helper()
	out := map[string]answer{}
	b, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: from, To: to})
	must(t, err)
	var sum float64
	for _, p := range b.Points {
		sum += p.OutboundBps * b.StepS / 8
	}
	eq(t, "bandwidth step", b.StepS, b.Step.Seconds())
	out["bandwidth"] = answer{b.Source, sum, b.Step}

	// A prefix makes the engine look its addresses up in the same Table.
	q := flowdata.HostQuery{Host: prefix("192.168.88.0/24"), From: from, To: to}
	h, err := s.HostTraffic(ctx, q)
	must(t, err)
	sum = 0
	for _, p := range h.Points {
		sum += p.SentBps * h.StepS / 8
	}
	out["host traffic"] = answer{h.Source, sum, time.Duration(h.StepS) * time.Second}
	d, err := s.HostDetail(ctx, q)
	must(t, err)
	out["host detail"] = answer{d.Source, d.SentBytes, 0}
	addrs, err := s.HostAddresses(ctx, q)
	must(t, err)
	out["host addresses"] = answer{"", float64(len(addrs)), 0}
	for _, dim := range []flowdata.TopDimension{flowdata.TopLocalHosts, flowdata.TopProtocols, flowdata.TopDevices} {
		top, err := s.Top(ctx, flowdata.TopQuery{Dimension: dim, From: from, To: to})
		must(t, err)
		out["top "+string(dim)] = answer{top.Source, top.TotalBytes, 0}
	}
	dom, err := s.TopDomains(ctx, flowdata.DomainQuery{From: from, To: to})
	must(t, err)
	out["domains"] = answer{dom.Source, dom.TotalBytes, 0}
	return out
}

// want is what answers gives when Bandwidth reads bw in steps of bwStep, and everything
// that starts at minute Rollups reads rollups in steps of step.
func want(bytes float64, bw flowdata.Source, bwStep time.Duration, rollups flowdata.Source, step time.Duration) map[string]answer {
	addrs := 0.0
	if bytes > 0 {
		addrs = 1
	}
	return map[string]answer{
		"bandwidth": {bw, bytes, bwStep}, "host traffic": {rollups, bytes, step}, "host detail": {rollups, bytes, 0},
		"host addresses": {"", addrs, 0}, "top hosts": {rollups, bytes, 0}, "top protocols": {rollups, bytes, 0},
		"top devices": {rollups, bytes, 0}, "domains": {rollups, bytes, 0},
	}
}

func sameAnswers(t *testing.T, what string, got, want map[string]answer) {
	t.Helper()
	for k, w := range want {
		if g := got[k]; g.Source != w.Source || !near(g.Bytes, w.Bytes) || g.Step != w.Step {
			t.Errorf("%s, %s:\n got: %+v\nwant: %+v", what, k, g, w)
		}
	}
}

// loadBuilt is load with the Domain Rollups built too.
func loadBuilt(t *testing.T, newEngine NewEngine, flows ...flow.Flow) flowdata.Store {
	t.Helper()
	s := newEngine(t)
	first, last := flows[0].Received, flows[0].Received
	for _, f := range flows {
		if f.Received.Before(first) {
			first = f.Received
		}
		if f.Received.After(last) {
			last = f.Received
		}
	}
	_, err := s.BuildDomainRollups(ctx, first)
	must(t, err)
	must(t, s.Write(ctx, flows))
	_, err = s.BuildDomainRollups(ctx, last.Add(time.Hour))
	must(t, err)
	return s
}

func drop(t *testing.T, s flowdata.Store, day time.Time, tables ...flowdata.Table) {
	t.Helper()
	for _, tb := range tables {
		days, err := s.Days(ctx, tb)
		must(t, err)
		if !slices.ContainsFunc(days, day.Equal) {
			t.Fatalf("no %s of %v to drop", tb, day)
		}
		_, err = s.DropDay(ctx, tb, day)
		must(t, err)
	}
}

func testKeptTables(t *testing.T, newEngine NewEngine) {
	// 1.2 MB over an hour of a day, and as much the same hour the next day.
	const bytes = 1_200_000
	day := t0.Truncate(24 * time.Hour)
	hour := outbound(t0, t0.Add(time.Hour), bytes)
	next := outbound(t0.Add(24*time.Hour), t0.Add(25*time.Hour), bytes)
	s := loadBuilt(t, newEngine, hour, next)
	raw, minute, hr := flowdata.SourceRaw, flowdata.SourceMinute, flowdata.SourceHour
	short := func() map[string]answer { return answers(t, s, t0, t0.Add(time.Hour)) }
	three := func() map[string]answer { return answers(t, s, t0.Add(-time.Hour), t0.Add(2*time.Hour)) }

	sameAnswers(t, "all kept, 1 h", short(), want(bytes, raw, 15*time.Second, minute, time.Minute))
	sameAnswers(t, "all kept, 3 h", three(), want(bytes, minute, time.Minute, minute, time.Minute))

	drop(t, s, day, flowdata.TableFlows)
	sameAnswers(t, "raw day dropped, 1 h", short(), want(bytes, minute, time.Minute, minute, time.Minute))
	sameAnswers(t, "raw day dropped, 3 h", three(), want(bytes, minute, time.Minute, minute, time.Minute))

	drop(t, s, day, flowdata.TableRollupMinute, flowdata.TableDomainMinute)
	sameAnswers(t, "minute day dropped, 1 h", short(), want(bytes, hr, time.Hour, hr, time.Hour))
	sameAnswers(t, "minute day dropped, 3 h", three(), want(bytes, hr, time.Hour, hr, time.Hour))
	// The next day still has every Table.
	sameAnswers(t, "the next day, 1 h", answers(t, s, t0.Add(24*time.Hour), t0.Add(25*time.Hour)), want(bytes, raw, 15*time.Second, minute, time.Minute))

	// Hour Rollups can't be cut finer, so half an hour of them is the two hours it touches,
	// and the answer says so.
	from, to := t0.Add(45*time.Minute), t0.Add(75*time.Minute)
	b, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: from, To: to})
	must(t, err)
	sameTime(t, "from", b.From, t0)
	sameTime(t, "to", b.To, t0.Add(2*time.Hour))
	eq(t, "points", len(b.Points), 2)
	eq(t, "rate of the hour", b.Points[0].OutboundBps, bps(bytes, 3600))
	q := flowdata.HostQuery{Host: prefix("192.168.88.44"), From: from, To: to}
	h, err := s.HostTraffic(ctx, q)
	must(t, err)
	d, err := s.HostDetail(ctx, q)
	must(t, err)
	tp := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: from, To: to})
	dm, err := s.TopDomains(ctx, flowdata.DomainQuery{From: from, To: to})
	must(t, err)
	for what, r := range map[string][2]time.Time{"host traffic": {h.From, h.To}, "host detail": {d.From, d.To}, "top": {tp.From, tp.To}, "domains": {dm.From, dm.To}} {
		sameTime(t, what+" from", r[0], t0)
		sameTime(t, what+" to", r[1], t0.Add(2*time.Hour))
	}
}

func testKeptEdge(t *testing.T, newEngine NewEngine) {
	// One Flow on each side of midnight. The older day is dropped, first raw, then by the
	// minute.
	s := loadBuilt(t, newEngine,
		outbound(midnight.Add(-30*time.Minute), midnight.Add(-20*time.Minute), 600_000),
		outbound(midnight.Add(20*time.Minute), midnight.Add(30*time.Minute), 60_000))
	day := midnight.Add(-24 * time.Hour)
	across := func() map[string]answer { return answers(t, s, midnight.Add(-time.Hour), midnight.Add(time.Hour)) }
	minute, hr := flowdata.SourceMinute, flowdata.SourceHour
	drop(t, s, day, flowdata.TableFlows)
	sameAnswers(t, "raw day dropped", across(), want(660_000, minute, time.Minute, minute, time.Minute))
	drop(t, s, day, flowdata.TableRollupMinute, flowdata.TableDomainMinute)
	sameAnswers(t, "minute day dropped", across(), want(660_000, hr, time.Hour, hr, time.Hour))
	// A window that starts at the edge is all there.
	sameAnswers(t, "from the edge", answers(t, s, midnight, midnight.Add(time.Hour)),
		want(60_000, flowdata.SourceRaw, 15*time.Second, minute, time.Minute))
}

func testKeptNewInstall(t *testing.T, newEngine NewEngine) {
	// Flowmon's first Flow came at 00:10, on a day in the middle of a month. Nothing before
	// that was dropped, so ranges that start before it lose no detail.
	s := loadBuilt(t, newEngine, instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, midnight.Add(10*time.Minute), 1000))
	raw, minute := flowdata.SourceRaw, flowdata.SourceMinute
	sameAnswers(t, "1 h", answers(t, s, midnight.Add(-30*time.Minute), midnight.Add(30*time.Minute)), want(1000, raw, 15*time.Second, minute, time.Minute))
	sameAnswers(t, "23 h", answers(t, s, midnight.Add(-22*time.Hour), midnight.Add(time.Hour)), want(1000, minute, 5*time.Minute, minute, 5*time.Minute))
	b, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: midnight.Add(-5 * 24 * time.Hour), To: midnight.Add(time.Hour)})
	must(t, err)
	eq(t, "5 days", [2]any{b.Source, b.Step}, [2]any{minute, 30 * time.Minute})
	// Nothing at all is kept of a window long before it.
	sameAnswers(t, "the day before", answers(t, s, t0.Add(-24*time.Hour), t0.Add(-23*time.Hour)), want(0, raw, 15*time.Second, minute, time.Minute))
}

func testKeptGap(t *testing.T, newEngine NewEngine) {
	// Flowmon was off for all of a day between two with Flows.
	s := loadBuilt(t, newEngine, outbound(t0, t0.Add(time.Minute), 1000), outbound(t0.Add(48*time.Hour), t0.Add(48*time.Hour+time.Minute), 1000))
	from := midnight.Add(23*time.Hour + 30*time.Minute)
	sameAnswers(t, "from the day off", answers(t, s, from, from.Add(time.Hour)), want(0, flowdata.SourceRaw, 15*time.Second, flowdata.SourceMinute, time.Minute))
}

// Every answer equals the traffic in the range it says it covers, whatever was dropped.
func testKeptRandom(t *testing.T, newEngine NewEngine) {
	rng := rand.New(rand.NewSource(7))
	first := time.Date(2026, 3, 24, 0, 0, 0, 0, time.UTC) // over a month's end and a DST change
	const days = 14
	bytes := map[time.Time]float64{}
	var fs []flow.Flow
	for d := range days {
		if d == 6 {
			continue // off for a day
		}
		for range 60 {
			when := first.Add(time.Duration(d)*24*time.Hour + time.Duration(rng.Intn(1440))*time.Minute)
			n := uint64(1 + rng.Intn(1000))
			fs = append(fs, instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, when, n))
			bytes[when] += float64(n)
		}
	}
	s := loadBuilt(t, newEngine, fs...)
	in := func(from, to time.Time) (n float64) {
		for at, b := range bytes {
			if !at.Before(from) && at.Before(to) {
				n += b
			}
		}
		return n
	}
	zone, err := time.LoadLocation("Europe/Stockholm")
	must(t, err)
	for _, dropped := range [][2]int{{0, 0}, {5, 0}, {8, 3}, {12, 9}, {13, 13}} {
		for d := range days {
			day := first.AddDate(0, 0, d)
			if d < dropped[0] {
				_, err := s.DropDay(ctx, flowdata.TableFlows, day)
				must(t, err)
			}
			if d < dropped[1] {
				for _, tb := range []flowdata.Table{flowdata.TableDomainMinute, flowdata.TableRollupMinute} {
					_, err := s.DropDay(ctx, tb, day)
					must(t, err)
				}
			}
		}
		for range 15 {
			from := first.Add(time.Duration(rng.Intn(days*1440)-600) * time.Minute).In(zone)
			length := []time.Duration{time.Duration(1+rng.Intn(150)) * time.Minute, time.Duration(1+rng.Intn(24*60)) * time.Minute, time.Duration(1+rng.Intn(9*24)) * time.Hour}[rng.Intn(3)]
			to := from.Add(length)
			check := func(what string, src flowdata.Source, f, e time.Time, got float64) {
				if src == flowdata.SourceHour {
					// Hours can't be cut, and an answer over a day or more doesn't say so in To.
					e = e.Add(time.Hour - 1).Truncate(time.Hour)
				}
				if want := in(f, e); !near(got, want) {
					t.Errorf("dropped %v, %s over %s from %s: %.0f from %s in [%s, %s), want %.0f", dropped, what, length, from, got, src, f, e, want)
				}
				if f.After(from) || e.Before(to) {
					t.Errorf("%s doesn't cover the window", what)
				}
			}
			b, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: from, To: to})
			must(t, err)
			var sum float64
			for _, p := range b.Points {
				sum += p.OutboundBps * b.StepS / 8
			}
			check("bandwidth", b.Source, b.From, b.To, sum)
			q := flowdata.HostQuery{Host: prefix("192.168.88.0/24"), From: from, To: to}
			h, err := s.HostTraffic(ctx, q)
			must(t, err)
			sum = 0
			for _, p := range h.Points {
				sum += p.SentBps * h.StepS / 8
			}
			check("host traffic", h.Source, h.From, h.To, sum)
			dt, err := s.HostDetail(ctx, q)
			must(t, err)
			check("host detail", dt.Source, dt.From, dt.To, dt.SentBytes)
			tp := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: from, To: to})
			check("top", tp.Source, tp.From, tp.To, tp.TotalBytes)
			dm, err := s.TopDomains(ctx, flowdata.DomainQuery{From: from, To: to})
			must(t, err)
			check("domains", dm.Source, dm.From, dm.To, dm.TotalBytes)
		}
	}
}
