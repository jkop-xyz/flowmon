package ingest

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/ipfix"
	"github.com/jkop-xyz/flowmon/internal/ipfix/ipfixtest"
)

// The Watermark decides which Flows are late, so it is exactly the 99th percentile of the
// last durationSamples durations of the last 24 hours at every Flow, through a full window,
// a quiet day and durations that repeat.
func TestWatermarkIsTheExactPercentile(t *testing.T) {
	at := now
	p := New(Options{Writer: &memWriter{}, Now: func() time.Time { return at }})
	rng := rand.New(rand.NewPCG(1, 2))
	var all []sample
	want := func() time.Duration {
		var ds []time.Duration
		for _, s := range all[max(0, len(all)-durationSamples):] {
			if at.Sub(s.at) <= WatermarkWindow {
				ds = append(ds, s.dur)
			}
		}
		if len(ds) == 0 {
			return WatermarkMargin
		}
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		return min(ds[len(ds)*99/100], WatermarkCap) + WatermarkMargin
	}
	late := 0
	for i := range 3 * durationSamples {
		switch {
		case i == durationSamples+100:
			at = at.Add(23 * time.Hour) // only some of the samples are a day old soon
		case i == 2*durationSamples:
			at = at.Add(25 * time.Hour) // all of them are
		default:
			at = at.Add(time.Second)
		}
		d := time.Duration(rng.IntN(30)) * time.Second
		if rng.IntN(60) == 0 {
			d = time.Duration(rng.IntN(45)) * time.Minute
		}
		end := at.Add(-LateLimit - time.Duration(rng.IntN(40*60))*time.Second)
		f := flow.Flow{Start: end.Add(-d), End: end, ExportTime: at, Received: at}
		w := time.Duration(0)
		if i%7 == 0 || i < 300 {
			w = want()
			if got := p.Watermark(exporter); got != w {
				t.Fatalf("Flow %d: Watermark %v, want %v", i, got, w)
			}
		}
		arrived := p.observe(exporter, &f, at)
		if w > 0 && (arrived == arrivedLate) != end.Before(at.Add(-w-LateLimit)) {
			t.Fatalf("Flow %d that ended %v ago with a Watermark of %v: arrival %v", i, at.Sub(end), w, arrived)
		}
		if arrived == arrivedLate {
			late++
			// A late Flow isn't sampled; the same one in time is.
			f.End = at
			f.Start = at.Add(-d)
			p.observe(exporter, &f, at)
		}
		all = append(all, sample{at: at, dur: d})
	}
	if late == 0 || late == 3*durationSamples {
		t.Errorf("%d late Flows: the test never saw both kinds", late)
	}
}

// BenchmarkRecords is the ingest path of one Flow, from its decoded record to the write
// queue, for an Exporter whose window of durations is full.
func BenchmarkRecords(b *testing.B) {
	for _, override := range []time.Duration{0, 10 * time.Minute} {
		b.Run(fmt.Sprintf("override=%v", override), func(b *testing.B) {
			p := New(Options{Writer: &memWriter{}, WatermarkOverride: override, Now: func() time.Time { return now }})
			// Durations up to two minutes, so the window stays as mixed as real traffic.
			rng := rand.New(rand.NewPCG(1, 2))
			recs := make([][]ipfix.Record, durationSamples)
			for i := range recs {
				rec := outboundRecord(now)
				rec.Fields[6].Raw = ipfixtest.U64(uint64(now.UnixMilli() - 1000 - rng.Int64N(120_000)))
				recs[i] = []ipfix.Record{rec}
				p.Records(exporter, recs[i])
			}
			for i := 0; b.Loop(); i++ {
				p.Records(exporter, recs[i%len(recs)])
			}
		})
	}
}
