package flowdata_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// busyRig is a rig whose moves see a store as busy as the test says: waitRows returns once n
// more Flows were written, and until then the new engine's copy of a day doesn't go on.
type busyRig struct {
	*rig
	flows atomic.Int64
	// writing says that writes are being made, without which there is nothing to wait for.
	writing atomic.Bool
	// perCopy is how many Flows arrive during the copy of each day, and perCompact during the
	// Compact after it.
	perCopy, perCompact int64
	// failWrites is how many of the writes made on the new engine from now on fail.
	failWrites atomic.Int32
	// slow is how many times as many Flows arrive as the new engine takes once the first day
	// with Flows is copied, 0 for no limit.
	slow atomic.Int64
	// pause is how many Flows arrive during the first write of Flows on the new engine after
	// the next copy of a day's Flows.
	pause, pausing atomic.Int64
	// away is how long, in nanoseconds, the old engine is away while what was kept during the
	// next copy of a day's Flows is written. It goes from away to leaving to gone.
	away, leaving, gone atomic.Int64
	copies              atomic.Int32
	// compacts is how many Compacts with maintenance as their context the new engine was asked
	// for.
	compacts atomic.Int32
	dir      string
}

type maintenanceKey struct{}

// maintenance is the context of the Compact that Flowmon's maintenance asks the Router for,
// which tells it from the one a copy makes.
var maintenance = context.WithValue(ctx, maintenanceKey{}, true)

// countWrites is the engine being moved from; it counts the Flows written to it.
type countWrites struct {
	flowdata.Store
	r *busyRig
}

func (c countWrites) Write(ctx context.Context, fs []flow.Flow) error {
	time.Sleep(time.Duration(c.r.gone.Swap(0)))
	err := c.Store.Write(ctx, fs)
	c.r.flows.Add(int64(len(fs)))
	return err
}

// waitRows waits until n more Flows were written to the old engine, or none will be.
func (r *busyRig) waitRows(ctx context.Context, n int64) error {
	for want := r.flows.Load() + n; r.flows.Load() < want && r.writing.Load(); {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	return nil
}

// busyTarget is the engine being moved to. Its copy of a day lasts until perCopy Flows have
// arrived, and while it compacts, which lasts until perCompact have, it refuses writes, as DuckDB
// does once they have waited for longer than they may.
type busyTarget struct {
	flowdata.Store
	r          *busyRig
	compacting *atomic.Bool
}

func (b busyTarget) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	if t == flowdata.TableFlows {
		b.r.copies.Add(1)
		if err := b.r.waitRows(ctx, b.r.perCopy); err != nil {
			return err
		}
		if n := b.r.pause.Swap(0); n > 0 {
			b.r.pausing.Store(n)
		}
		if d := b.r.away.Swap(0); d > 0 {
			b.r.leaving.Store(d)
		}
	}
	return b.Store.ReplaceDay(ctx, t, day, rows)
}

func (b busyTarget) Compact(ctx context.Context) error {
	if ctx.Value(maintenanceKey{}) != nil {
		b.r.compacts.Add(1)
	}
	b.compacting.Store(true)
	defer b.compacting.Store(false)
	if err := b.r.waitRows(ctx, b.r.perCompact); err != nil {
		return err
	}
	return b.Store.Compact(ctx)
}

func (b busyTarget) Write(ctx context.Context, fs []flow.Flow) error {
	if b.compacting.Load() {
		return context.DeadlineExceeded
	}
	if b.r.failWrites.Add(-1) >= 0 {
		return errors.New("injected: the new engine failed")
	}
	if d := b.r.leaving.Swap(0); d > 0 {
		b.r.gone.Store(d)
	}
	if err := b.r.waitRows(ctx, b.r.pausing.Swap(0)); err != nil {
		return err
	}
	if n := b.r.slow.Load(); n > 0 && b.r.copies.Load() > 0 {
		// Not for long: outside a copy nothing arrives until this returns.
		wctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_ = b.r.waitRows(wctx, n*int64(len(fs)))
	}
	return b.Store.Write(ctx, fs)
}

func newBusyRig(t *testing.T, perCopy int64) *busyRig {
	r := &busyRig{rig: newRig(t), perCopy: perCopy, perCompact: 1, dir: t.TempDir()}
	r.fill(4, 200)
	r.reboot()
	return r
}

// reboot is a restart of Flowmon.
func (r *busyRig) reboot() {
	r.stop()
	active, _ := storemove.ActiveID(ctx, r.ledger, "flows")
	side, err := r.open(ctx, active)
	if err != nil {
		r.t.Fatal(err)
	}
	if active == storemove.Builtin {
		side.Store = countWrites{side.Store, r}
	}
	r.router = flowdata.NewRouter(side, nil)
	r.mover = storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: r.router, Dir: r.dir, Opener: func(ctx context.Context, id string) (*flowdata.Side, error) {
			s, err := r.open(ctx, id)
			if err != nil || id == storemove.Builtin {
				return s, err
			}
			return &flowdata.Side{Store: busyTarget{s.Store, r, new(atomic.Bool)}, Closer: s.Closer}, nil
		}},
		Ledger: r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := r.mover.Resume(ctx); err != nil {
		r.t.Fatal(err)
	}
}

// writeAlways writes to the router and the reference without a pause until stop is called.
// Every batch is of now, and some reach over midnight, into yesterday.
func (r *busyRig) writeAlways() (mu *sync.RWMutex, stop func()) {
	r.writing.Store(true)
	mu, done, ended := new(sync.RWMutex), make(chan struct{}), make(chan error, 1)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-done:
				ended <- nil
				return
			case <-time.After(time.Millisecond):
			}
			end := time.Now().UTC()
			if i%3 == 0 {
				end = today.Add(5 * time.Second) // 20 Flows a second apart
			}
			b := aBatch(5000+i, end, 20)
			mu.RLock()
			err := b.write(r.t, r.router)
			mu.RUnlock()
			if err == nil {
				err = b.write(r.t, r.ref)
			}
			if err != nil {
				ended <- err
				return
			}
		}
	}()
	return mu, sync.OnceFunc(func() {
		r.writing.Store(false)
		close(done)
		if err := <-ended; err != nil {
			r.t.Error(err)
		}
	})
}

func (r *busyRig) moveAndCompare(during func(mu *sync.RWMutex)) {
	r.t.Helper()
	mu, stop := r.writeAlways()
	defer stop()
	if err := r.mover.Start(ctx, "other"); err != nil {
		r.t.Fatal(err)
	}
	during(mu)
	r.waitPhase(storemove.Switched)
	stop()
	same(r.t, "after the move", dump(r.t, r.router), dump(r.t, r.ref))
	if left, err := os.ReadDir(r.dir); err != nil || len(left) > 0 {
		r.t.Errorf("the move left %v behind (%v)", left, err)
	}
}

// During the copy of every day, today's included, several times more arrives than is kept in
// memory, and writes never stop.
func TestAMoveOfABusyStoreFinishes(t *testing.T) {
	t.Cleanup(flowdata.KeepLimits(100, 1<<30, 60))
	r := newBusyRig(t, 400)
	r.moveAndCompare(func(*sync.RWMutex) {})
}

// The new engine fails in the middle of what was kept in the file.
func TestAMoveOfABusyStoreSurvivesAFailingEngine(t *testing.T) {
	t.Cleanup(flowdata.KeepLimits(100, 1<<30, 60))
	r := newBusyRig(t, 400)
	r.moveAndCompare(func(*sync.RWMutex) {
		for range 2 {
			n := r.copies.Load()
			for deadline := time.Now().Add(30 * time.Second); r.copies.Load() == n && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
			r.failWrites.Store(1)
		}
	})
}

func TestAMoveOfABusyStoreSurvivesARestart(t *testing.T) {
	t.Cleanup(flowdata.KeepLimits(100, 1<<30, 60))
	r := newBusyRig(t, 400)
	r.moveAndCompare(func(mu *sync.RWMutex) {
		for range 2 {
			if err := r.waitRows(ctx, 500); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			r.reboot()
			mu.Unlock()
		}
	})
}

// More arrives than the file may hold. The move gives up the copy at once, says so and
// doesn't switch, writes go on, and it finishes once nothing arrives.
func TestAMoveSaysWhenMoreArrivesThanItCanKeep(t *testing.T) {
	const forever = 1 << 40
	for name, during := range map[string]func(r *busyRig){
		"while the day is copied": func(r *busyRig) { r.perCopy = forever },
		"while it is compacted":   func(r *busyRig) { r.perCompact = forever },
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(flowdata.KeepLimits(100, 1, 60))
			r := newBusyRig(t, 0)
			during(r)
			_, stop := r.writeAlways()
			defer stop()
			if err := r.mover.Start(ctx, "other"); err != nil {
				t.Fatal(err)
			}
			r.waitWaiting("than there is room to keep")
			if s := r.mover.Status(); s.Phase != storemove.Moving {
				t.Fatalf("status %+v", s)
			}
			stop()
			r.waitPhase(storemove.Switched)
			same(t, "after the move", dump(t, r.router), dump(t, r.ref))
		})
	}
}

// An engine that takes Flows more slowly than they arrive never catches up, and each round of
// what was kept takes longer than the last. The move doesn't wait for rounds to end before it
// says so, and finishes when the engine is fast enough.
func TestAMoveSaysWhenTheNewEngineIsTooSlow(t *testing.T) {
	t.Cleanup(flowdata.KeepLimits(100, 1<<30, 60))
	t.Cleanup(flowdata.OutpacedAfter(500 * time.Millisecond))
	r := newBusyRig(t, 400)
	r.slow.Store(20)
	r.moveAndCompare(func(*sync.RWMutex) {
		r.waitWaiting("slower than they arrive")
		r.slow.Store(0)
	})
}

// During one write of what was kept, three times more arrives than during the whole copy of
// the day. An engine that catches up after that isn't too slow, and no day is copied twice.
func TestAPauseOfTheNewEngineIsNotTooSlow(t *testing.T) {
	t.Cleanup(flowdata.KeepLimits(100, 1<<30, 60))
	r := newBusyRig(t, 400)
	r.pause.Store(1200)
	r.moveAndCompare(func(*sync.RWMutex) {})
	r.eachDayCopiedOnce()
}

// The old engine is away for a while, a restart for one, and the write that waits for it
// holds up the mover. That says nothing about the new engine.
func TestAnOldEngineThatIsAwayDoesNotMakeTheNewOneTooSlow(t *testing.T) {
	t.Cleanup(flowdata.KeepLimits(100, 1<<30, 60))
	t.Cleanup(flowdata.OutpacedAfter(time.Second))
	r := newBusyRig(t, 400)
	r.away.Store(int64(2 * time.Second))
	r.moveAndCompare(func(*sync.RWMutex) {})
	if r.away.Load()+r.leaving.Load()+r.gone.Load() != 0 {
		t.Error("the old engine was never away")
	}
	r.eachDayCopiedOnce()
}

func (r *busyRig) eachDayCopiedOnce() {
	r.t.Helper()
	t := r.t
	days, err := r.router.Days(ctx, flowdata.TableFlows)
	if err != nil {
		t.Fatal(err)
	}
	if n := int(r.copies.Load()); n != len(days) {
		t.Errorf("%d copies of %d days", n, len(days))
	}
}

// waitWaiting returns once the move says that it waits, for a reason that has why in it.
func (r *busyRig) waitWaiting(why string) {
	r.t.Helper()
	for deadline := time.Now().Add(60 * time.Second); !strings.Contains(r.mover.Status().Waiting, why); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("the move doesn't say %q: %+v", why, r.mover.Status())
		}
	}
}

// keptFiles is how many files of kept writes this process has open. They have no name.
func keptFiles(t *testing.T) (n int) {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("no /proc to see open files in")
	}
	for _, fd := range fds {
		if to, _ := os.Readlink("/proc/self/fd/" + fd.Name()); strings.Contains(to, "flowmon-move-") {
			n++
		}
	}
	return n
}

// The file takes room until it is closed, up to gigabytes of it, so a move that ends in the
// middle of a copy closes it at once.
func TestAnEndedMoveClosesTheFileOfKeptWrites(t *testing.T) {
	for name, end := range map[string]func(r *busyRig) error{
		"cancel":   func(r *busyRig) error { return r.mover.Cancel(ctx) },
		"shutdown": func(r *busyRig) error { r.mover.Close(); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(flowdata.KeepLimits(100, 1<<30, 60))
			r := newBusyRig(t, 1<<40) // no copy ends
			_, stop := r.writeAlways()
			defer stop()
			if err := r.mover.Start(ctx, "other"); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(60 * time.Second); keptFiles(t) == 0; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("nothing is kept in a file: %+v", r.mover.Status())
				}
			}
			if err := end(r); err != nil {
				t.Fatal(err)
			}
			if n := keptFiles(t); n != 0 {
				t.Errorf("%d files of kept writes are still open", n)
			}
		})
	}
}

// Maintenance compacts every ten minutes. On the new engine that could keep the writes of a
// copy waiting for longer than they may, so it is asked for that only while the move rests.
func TestMaintenanceLeavesTheNewEngineAloneWhileADayIsCopied(t *testing.T) {
	r := newBusyRig(t, 1)
	r.perCompact = 0
	r.writing.Store(true) // nothing is written, so the copy goes on until this is false
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(60 * time.Second); !done(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v", what, r.mover.Status())
			}
		}
	}
	compact := func() {
		t.Helper()
		if err := r.router.Compact(maintenance); err != nil {
			t.Fatal(err)
		}
	}
	wait("no copy began", func() bool { return r.copies.Load() > 0 })
	compact()
	if r.compacts.Load() != 0 {
		t.Error("the new engine was compacted while a day was copied to it")
	}
	if err := r.mover.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	r.writing.Store(false)
	wait("the new engine isn't compacted while the move is paused", func() bool { compact(); return r.compacts.Load() > 0 })
}

// The latest name of an ASN Owner is the one it has, so the writes kept during a copy have to
// be made in the order they arrived, whether they were kept in memory or in the file.
func TestKeptWritesAreMadeInOrder(t *testing.T) {
	for name, mem := range map[string]int{"in memory": 100, "in memory, then in the file": 3} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(flowdata.KeepLimits(mem, 1<<30, 60))
			r := newRig(t)
			r.fill(1, 20)
			release := holdFirstCopy(t, r)
			for i := range 6 {
				f := aFlow(0, today.Add(time.Duration(i)*time.Second))
				f.PeerASNOrg = fmt.Sprintf("Name %d", i)
				for _, s := range []flowdata.Store{r.router, r.ref} {
					if err := s.Write(ctx, []flow.Flow{f}); err != nil {
						t.Fatal(err)
					}
				}
			}
			release()
			r.waitPhase(storemove.Switched)
			same(t, "after the move", dump(t, r.router), dump(t, r.ref))
		})
	}
}
