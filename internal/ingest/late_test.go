package ingest

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkop-xyz/flowmon/internal/ipfix"
)

// LateFor is the end of what accept takes, whatever Watermark the Exporter has by then.
func TestLateForIsTheOldestFlowThatIsAccepted(t *testing.T) {
	for _, override := range []time.Duration{0, 5 * time.Minute, 2 * time.Hour} {
		at := now
		p := New(Options{Writer: &memWriter{}, WatermarkOverride: override, Now: func() time.Time { return at }})
		if override == 0 {
			// Long Flows give the Exporter the largest Watermark there is.
			p.timing[exporter] = &timing{}
			p.timing[exporter].durations.add(sample{at: now, dur: 5 * time.Hour})
		}
		limit := p.LateFor()
		at = now.Add(limit - time.Second) // the record's Flow ended a second before now
		p.Records(exporter, []ipfix.Record{outboundRecord(now)})
		if st := p.Stats(); st.Late != 0 {
			t.Errorf("override %v: a Flow that ended %v ago is refused: %+v", override, limit, st)
		}
		at = at.Add(time.Millisecond)
		p.Records(exporter, []ipfix.Record{outboundRecord(now)})
		if st := p.Stats(); st.Late != 1 {
			t.Errorf("override %v: a Flow that ended over %v ago is taken: %+v", override, limit, st)
		}
	}
}

// A Flow that waits for the Flow Store can be written long after it could be accepted.
func TestLateForCountsTheFlowsThatWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &blockedWriter{free: make(chan struct{})}
		p := New(Options{Writer: w})
		none := p.LateFor()
		ctx, cancel := context.WithCancel(t.Context())
		wait := start(ctx, p)
		p.Records(exporter, []ipfix.Record{outboundRecord(time.Now())})
		time.Sleep(5 * time.Hour)
		p.Records(exporter, []ipfix.Record{outboundRecord(time.Now())})
		time.Sleep(5 * time.Hour)
		if got := p.LateFor(); got != none+10*time.Hour {
			t.Errorf("while a Flow waits for 10 h: %v, want %v", got, none+10*time.Hour)
		}
		close(w.free)
		time.Sleep(5 * time.Second)
		if got := p.LateFor(); got != none {
			t.Errorf("once it is written: %v, want %v", got, none)
		}
		cancel()
		wait()
	})
}
