package flowdata_test

import (
	"context"
	"errors"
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
