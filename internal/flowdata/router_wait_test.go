package flowdata_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// awayStore is an engine that can go away. A Write then waits for it, as an engine's does.
type awayStore struct {
	flowdata.Store
	away *atomic.Bool
}

func (a awayStore) Write(ctx context.Context, fs []flow.Flow) error {
	return flowdata.KeepTrying(ctx, func(error) flowdata.Trouble { return flowdata.Away }, func() error {
		if a.away.Load() {
			return errors.New("connection refused")
		}
		return a.Store.Write(ctx, fs)
	})
}

// A batch of Flows waits for as long as the engine is away. The detectors and the SNMP
// polls make their writes in the loop that does their other work, so those don't.
func TestOtherWritesDoNotWaitLongForFlows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var away atomic.Bool
		away.Store(true)
		r := flowdata.NewRouter(&flowdata.Side{Store: awayStore{away: &away}}, nil)
		wctx, stop := context.WithCancel(t.Context())
		flows := make(chan error, 1)
		go func() { flows <- r.Write(wctx, []flow.Flow{aFlow(1, time.Now())}) }()
		synctest.Wait()
		for name, write := range map[string]func(context.Context) error{
			"DNS Queries": func(c context.Context) error { return r.WriteDNS(c, []flowdata.DNSQuery{{Time: time.Now()}}) },
			"Interface Counters": func(c context.Context) error {
				return r.WriteInterfaceSamples(c, []series.InterfaceSample{{At: time.Now()}})
			},
			"Device Health": func(c context.Context) error { return r.WriteHealth(c, series.Health{At: time.Now()}) },
			"SNMP hours": func(c context.Context) error {
				return r.AddSNMPDelta(c, exporter, "ether1", flowdata.SNMPHour{Hour: time.Now()})
			},
			"first seen": func(c context.Context) error { return r.RecordSeen(c, []flowdata.Seen{{}}) },
		} {
			begin := time.Now()
			// Without a limit of its own it would wait until this ends.
			c, cancel := context.WithTimeout(t.Context(), time.Hour)
			err := write(c)
			cancel()
			if took := time.Since(begin); !errors.Is(err, context.DeadlineExceeded) || took > flowdata.WriteTimeout {
				t.Errorf("%s: %v after %v, want an error within %v", name, err, took, flowdata.WriteTimeout)
			}
		}
		select {
		case err := <-flows:
			t.Errorf("the Flows were given up: %v", err)
		default:
		}
		stop()
		<-flows
	})
}

// heldReplace holds the first ReplaceDay of the flows table of day until release, and then
// fails it with fail, if set.
type heldReplace struct {
	flowdata.Store
	day              time.Time
	started, release chan struct{}
	fail             error
	tries            *atomic.Int32
}

func (h heldReplace) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	if t == flowdata.TableFlows && day.Equal(h.day) && h.tries.Add(1) == 1 {
		close(h.started)
		<-h.release
		if h.fail != nil {
			return h.fail
		}
	}
	return h.Store.ReplaceDay(ctx, t, day, rows)
}

// The old engine goes away while a day is copied, and a batch of Flows waits for it. The
// move can still be cancelled, whether the copy then fails or goes on.
func TestAMoveIsCancelledWhileTheOldEngineIsAway(t *testing.T) {
	for name, fail := range map[string]error{"the copy fails": errors.New("injected"), "the copy goes on": nil} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.fill(2, 100)
			var away atomic.Bool
			started, release := make(chan struct{}), make(chan struct{})
			var tries atomic.Int32
			r.mover.Close()
			r.router = flowdata.NewRouter(&flowdata.Side{Store: awayStore{r.router.Active().Store, &away}}, nil)
			r.mover = storemove.New("flows", storemove.Options{
				Subject: flowdata.MoveSubject{Router: r.router, Opener: func(ctx context.Context, id string) (*flowdata.Side, error) {
					s, err := r.open(ctx, id)
					if err != nil || id == storemove.Builtin {
						return s, err
					}
					return &flowdata.Side{Store: heldReplace{Store: s.Store, day: today.AddDate(0, 0, -1), started: started, release: release, fail: fail, tries: &tries}, Closer: s.Closer}, nil
				}},
				Ledger: r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
			})
			if err := r.mover.Start(ctx, "other"); err != nil {
				t.Fatal(err)
			}
			<-started
			away.Store(true)
			wctx, stopIngest := context.WithCancel(ctx)
			defer stopIngest()
			ingest := make(chan error, 1)
			go func() { ingest <- r.router.Write(wctx, []flow.Flow{aFlow(1, time.Now())}) }()
			time.Sleep(100 * time.Millisecond) // it waits by now
			close(release)
			time.Sleep(100 * time.Millisecond) // and the copy waits for it

			cancelled := make(chan error, 1)
			go func() { cancelled <- r.mover.Cancel(ctx) }()
			select {
			case err := <-cancelled:
				if err != nil {
					t.Error(err)
				}
				if r.router.Moving() {
					t.Error("still moving after Cancel")
				}
			case <-time.After(10 * time.Second):
				t.Error("Cancel waits for the engine that is away")
				stopIngest()
				<-cancelled
			}
			// The Flows wait on, and land when the engine is back.
			away.Store(false)
			if err := <-ingest; err != nil && !t.Failed() {
				t.Errorf("writing the Flows that waited: %v", err)
			}
		})
	}
}

// slowOld is an old engine whose Write, once hold is set, and whose BuildTopRemote wait for
// release and don't look at their context, like a server that is busy.
type slowOld struct {
	flowdata.Store
	hold             *atomic.Bool
	entered, release chan struct{}
}

func (s slowOld) wait() {
	if s.hold.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
}

func (s slowOld) Write(ctx context.Context, fs []flow.Flow) error {
	s.wait()
	return s.Store.Write(ctx, fs)
}

func (s slowOld) BuildTopRemote(ctx context.Context, now time.Time, watermark time.Duration) (int, error) {
	s.wait()
	return s.Store.BuildTopRemote(ctx, now, watermark)
}

// slowRig is a rig whose old engine is a slowOld.
func slowRig(t *testing.T) (*rig, slowOld) {
	r := newRig(t)
	r.mover.Close()
	old := slowOld{r.router.Active().Store, new(atomic.Bool), make(chan struct{}), make(chan struct{})}
	r.router = flowdata.NewRouter(&flowdata.Side{Store: old, Closer: r.router.Active().Closer}, nil)
	r.mover = storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: r.router, Opener: r.open},
		Ledger:  r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	return r, old
}

func soon(t *testing.T, what string, ch <-chan error) {
	t.Helper()
	select {
	case err := <-ch:
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%s is still waiting", what)
	}
}

// A move resumes with every day copied, while a batch of Flows is being written to the old
// engine alone. The switch waits for it, and the batch is copied.
func TestAWriteUnderWayWhenAMoveResumesIsCopied(t *testing.T) {
	r, old := slowRig(t)
	r.fill(1, 10)
	copied, err := r.open(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	r2 := flowdata.MoveSubject{Router: flowdata.NewRouter(r.router.Active(), nil)}
	st := storemove.State{Store: "flows", Active: storemove.Builtin, Target: "other", Started: time.Now(), Copied: map[time.Time]int64{}}
	days, err := r2.Active().Days(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range days {
		n, err := r2.CopyDay(ctx, r2.Active(), copied, d)
		if err != nil {
			t.Fatal(err)
		}
		st.Copied[storemove.Day(d)] = n
	}
	copied.Close()
	if err := r.ledger.SaveMove(ctx, st); err != nil {
		t.Fatal(err)
	}

	late := []flow.Flow{aFlow(9999, today.Add(time.Hour))}
	if err := r.ref.Write(ctx, late); err != nil {
		t.Fatal(err)
	}
	old.hold.Store(true)
	written := make(chan error, 1)
	go func() { written <- r.router.Write(ctx, late) }()
	<-old.entered
	if err := r.mover.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if p := r.mover.Status().Phase; p != storemove.Moving {
		t.Errorf("the move is %s although a write to the old engine is under way", p)
	}
	close(old.release)
	soon(t, "the write", written)
	r.waitPhase(storemove.Switched)
	same(t, "after the switch", dump(t, r.router), dump(t, r.ref))
}

// Cancel doesn't wait for a write or a build of the old engine that the move waits for, and
// both work afterwards.
func TestAMoveIsCancelledWhileItWaitsForTheOldEngine(t *testing.T) {
	cancel := func(t *testing.T, r *rig) {
		t.Helper()
		time.Sleep(200 * time.Millisecond) // the move waits by now
		cancelled := make(chan error, 1)
		go func() { cancelled <- r.mover.Cancel(ctx) }()
		soon(t, "Cancel", cancelled)
	}
	build := func(r *rig) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := r.router.BuildTopRemote(ctx, time.Now(), 0)
			done <- err
		}()
		return done
	}
	start := func(t *testing.T, r *rig) {
		t.Helper()
		if err := r.mover.Start(ctx, "other"); err != nil {
			t.Fatal(err)
		}
	}
	for name, run := range map[string]func(t *testing.T, r *rig, old slowOld) (running <-chan error){
		"a write when it begins": func(t *testing.T, r *rig, old slowOld) <-chan error {
			old.hold.Store(true)
			done := make(chan error, 1)
			go func() { done <- r.router.Write(ctx, []flow.Flow{aFlow(1, time.Now())}) }()
			<-old.entered
			start(t, r)
			return done
		},
		"a build when it begins": func(t *testing.T, r *rig, old slowOld) <-chan error {
			old.hold.Store(true)
			done := build(r)
			<-old.entered
			start(t, r)
			return done
		},
		"a build when it goes on after a pause": func(t *testing.T, r *rig, old slowOld) <-chan error {
			st := storemove.State{Store: "flows", Active: storemove.Builtin, Target: "other", Paused: true, Started: time.Now(), Copied: map[time.Time]int64{}}
			if err := r.ledger.SaveMove(ctx, st); err != nil {
				t.Fatal(err)
			}
			old.hold.Store(true)
			if err := r.mover.Resume(ctx); err != nil {
				t.Fatal(err)
			}
			var done <-chan error
			for { // until the move is quiet a build does nothing
				done = build(r)
				select {
				case <-old.entered:
				case <-done:
					continue
				}
				break
			}
			if err := r.mover.Continue(ctx); err != nil {
				t.Fatal(err)
			}
			return done
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, old := slowRig(t)
			r.fill(1, 10)
			var once sync.Once
			release := func() { once.Do(func() { close(old.release) }) }
			t.Cleanup(release)
			running := run(t, r, old)
			cancel(t, r)
			release()
			soon(t, "what the move waited for", running)
			soon(t, "the next build", build(r))
			written := make(chan error, 1)
			go func() { written <- r.router.Write(ctx, []flow.Flow{aFlow(2, time.Now())}) }()
			soon(t, "the next write", written)
			r.mover.Close()
			start(t, r)
			r.waitPhase(storemove.Switched)
		})
	}
}
