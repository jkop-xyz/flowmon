package ingest

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/ipfix"
)

// blockedWriter is a Flow Store that is busy until free is closed.
type blockedWriter struct {
	memWriter
	free chan struct{}
}

func (w *blockedWriter) Write(ctx context.Context, fs []flow.Flow) error {
	select {
	case <-w.free:
		return w.memWriter.Write(ctx, fs)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func start(ctx context.Context, p *Pipeline) (wait func()) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); p.Run(ctx) }()
	return wg.Wait
}

func TestABusyFlowStoreLosesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &blockedWriter{free: make(chan struct{})}
		enriched := 0
		p := New(Options{Writer: w, BatchSize: 2, Enrich: func(*flow.Flow) { enriched++ }})
		ctx, cancel := context.WithCancel(t.Context())
		wait := start(ctx, p)
		first := time.Now()
		for range 5 {
			p.Records(exporter, []ipfix.Record{outboundRecord(time.Now())})
			time.Sleep(time.Second)
		}
		time.Sleep(20 * time.Minute)
		if st := p.Stats(); st.Dropped != 0 || st.WriteErrors != 0 || st.Written != 0 || st.Queued == 0 {
			t.Errorf("while the store is busy: %+v", st)
		}
		if got := p.OldestWaiting(); !got.Equal(first) {
			t.Errorf("oldest waiting Flow received %v, want %v", got, first)
		}
		close(w.free)
		time.Sleep(5 * time.Second)
		if n := w.count(); n != 5 || enriched != 5 {
			t.Errorf("%d Flows written and %d enriched, want 5 each", n, enriched)
		}
		if got := p.OldestWaiting(); !got.IsZero() {
			t.Errorf("oldest waiting Flow received %v when none waits", got)
		}
		cancel()
		wait()
	})
}

func TestShutdownIsBoundedWhileTheFlowStoreIsAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &blockedWriter{free: make(chan struct{})}
		p := New(Options{Writer: w, BatchSize: 1, Logger: slog.New(slog.DiscardHandler)})
		ctx, cancel := context.WithCancel(t.Context())
		wait := start(ctx, p)
		for range 5 {
			p.Records(exporter, []ipfix.Record{outboundRecord(time.Now())})
		}
		time.Sleep(time.Hour)
		cancel()
		stopping := time.Now()
		wait()
		if took := time.Since(stopping); took > 31*time.Second {
			t.Errorf("shutdown took %v", took)
		}
		if st := p.Stats(); st.Written != 0 || st.WriteErrors != 5 || st.Discarded != 5 {
			t.Errorf("after the shutdown: %+v, want 5 Flows discarded", st)
		}
	})
}

type refusingWriter struct {
	memWriter
	refuse int
}

func (w *refusingWriter) Write(ctx context.Context, fs []flow.Flow) error {
	if w.refuse > 0 {
		w.refuse--
		return errors.New("no such column")
	}
	return w.memWriter.Write(ctx, fs)
}

func TestARefusedBatchIsDiscardedAndTheNextOneWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &refusingWriter{refuse: 1}
		p := New(Options{Writer: w, BatchSize: 2, Logger: slog.New(slog.DiscardHandler)})
		ctx, cancel := context.WithCancel(t.Context())
		wait := start(ctx, p)
		for range 4 {
			p.Records(exporter, []ipfix.Record{outboundRecord(time.Now())})
		}
		time.Sleep(5 * time.Second)
		if st := p.Stats(); st.Written != 2 || st.WriteErrors != 1 || st.Discarded != 2 {
			t.Errorf("%+v, want one batch of 2 discarded and one written", st)
		}
		cancel()
		wait()
	})
}
