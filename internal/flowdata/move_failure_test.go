package flowdata_test

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// failFirstReplace fails the first ReplaceDay of the flows table of day, after waiting for
// release, as a copy that fails (a server error, Cancel, a restart) does.
type failFirstReplace struct {
	flowdata.Store
	day     time.Time
	started chan struct{}
	release chan struct{}
	tries   *atomic.Int32
}

func (f failFirstReplace) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	if t == flowdata.TableFlows && day.Equal(f.day) && f.tries.Add(1) == 1 {
		close(f.started)
		<-f.release
		return errors.New("injected: the copy failed")
	}
	return f.Store.ReplaceDay(ctx, t, day, rows)
}

// An additive write to an existing row of an already copied day, kept while another day is
// copied, is dropped when that copy fails. The row count doesn't change, so the final check
// switches with the wrong value.
func TestAKeptAdditiveWriteIsNotLostWithAFailedCopy(t *testing.T) {
	r := newRig(t)
	r.fill(3, 100)
	newest := today.AddDate(0, 0, -1)
	oldest := today.AddDate(0, 0, -3)
	started, release := make(chan struct{}), make(chan struct{})
	var tries atomic.Int32
	r.mover.Close()
	r.router = flowdata.NewRouter(r.router.Active(), nil)
	r.mover = storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: r.router, Opener: func(ctx context.Context, id string) (*flowdata.Side, error) {
			s, err := r.open(ctx, id)
			if err != nil || id == storemove.Builtin {
				return s, err
			}
			return &flowdata.Side{Store: failFirstReplace{Store: s.Store, day: newest, started: started, release: release, tries: &tries}, Closer: s.Closer}, nil
		}},
		Ledger: r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	<-started
	// The oldest day is copied by now; this adds to its 06:00 SNMP hour, which exists.
	d := flowdata.SNMPHour{Hour: oldest.Add(6 * time.Hour), InOctets: 1_000_000, OutOctets: 1, InPackets: 1, OutPackets: 1, Complete: true}
	for _, s := range []flowdata.Store{r.router, r.ref} {
		if err := s.AddSNMPDelta(ctx, exporter, "ether1", d); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	r.waitPhase(storemove.Switched)
	same(t, "after the move", dump(t, r.router), dump(t, r.ref))
}

// A Top Remote IPs list that was stale on the old engine (Flows added to its period after it
// was built) is noted as built and current on the new one, so it is never built again.
func TestAStaleTopRemoteListIsCopiedAsStale(t *testing.T) {
	r := newRig(t)
	r.fill(3, 100)
	// A Flow that ends in an hour whose list is built, received now: the list is stale.
	late := aBatch(500, today.AddDate(0, 0, -2).Add(6*time.Hour+30*time.Minute), 10)
	for _, s := range []flowdata.Store{r.router, r.ref} {
		if err := s.Write(ctx, late.flows); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(storemove.Switched)
	for _, s := range []flowdata.Store{r.router, r.ref} {
		n, err := s.BuildTopRemote(ctx, today, 5*time.Minute)
		t.Logf("built %d periods", n)
		if err != nil {
			t.Fatal(err)
		}
	}
	same(t, "after the move and a build", dump(t, r.router), dump(t, r.ref))
}

// While a move is paused it copies nothing, so the builders run on the old engine instead of
// stopping for as long as the pause lasts, and the days they changed are copied again.
func TestBuildersRunWhileAMoveIsPausedAndTheirDaysAreCopiedAgain(t *testing.T) {
	r := newRig(t)
	r.fill(3, 100)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.mover.Close()
	r.router = flowdata.NewRouter(r.router.Active(), nil)
	r.mover = storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: r.router, Opener: func(ctx context.Context, id string) (*flowdata.Side, error) {
			s, err := r.open(ctx, id)
			if err != nil || id == storemove.Builtin {
				return s, err
			}
			return &flowdata.Side{Store: holdReplace{Store: s.Store, started: started, release: release, once: &once}, Closer: s.Closer}, nil
		}},
		Ledger: r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := r.mover.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	// Copying a day, builders hold back; Retention keeps a raw day Domain Rollups haven't counted.
	later := today.Add(40 * time.Hour)
	if n, err := r.router.BuildDomainRollups(ctx, later); n != 0 || err != nil {
		t.Fatalf("a build ran while a day was copied: %d, %v", n, err)
	}
	if err := aBatch(900, today.Add(time.Minute), 5).write(t, r.router); err != nil {
		t.Fatal(err)
	}
	if dropped, err := r.router.DropDay(ctx, flowdata.TableFlows, today); dropped || err != nil {
		t.Errorf("retention dropped a raw day Domain Rollups haven't counted: %v, %v", dropped, err)
	}
	close(release)
	deadline := time.Now().Add(30 * time.Second)
	for {
		built, _ := r.router.DomainRollupsBuilt(ctx)
		if _, err := r.router.BuildDomainRollups(ctx, later); err != nil {
			t.Fatal(err)
		}
		if after, _ := r.router.DomainRollupsBuilt(ctx); after.After(built) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the builders never ran while the move was paused")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := aBatch(900, today.Add(time.Minute), 5).write(t, r.ref); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ref.BuildDomainRollups(ctx, later); err != nil {
		t.Fatal(err)
	}
	if err := r.mover.Continue(ctx); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(storemove.Switched)
	same(t, "after a move that was paused while the builders ran", dump(t, r.router), dump(t, r.ref))
}

// A move can't start from an engine that was down at start, and says why.
func TestAMoveWontStartFromAnEngineThatIsDown(t *testing.T) {
	r := newRig(t)
	router := flowdata.NewRouter(&flowdata.Side{Store: flowdata.NewUnavailable(errors.New("connection refused"))}, nil)
	m := storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: router, Opener: r.open},
		Ledger:  r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond,
	})
	defer m.Close()
	if err := m.Start(ctx, "other"); !errors.Is(err, storemove.ErrSourceDown) {
		t.Errorf("Start from an engine that is down: %v", err)
	}
}

// Flows that arrive before an engine that was down at start can be opened wait for it.
func TestFlowsWaitForAnEngineThatIsDownAtStart(t *testing.T) {
	old := flowdata.RetryWait
	flowdata.RetryWait = time.Millisecond
	t.Cleanup(func() { flowdata.RetryWait = old })
	r := newRig(t)
	engine := r.router.Active()
	before := dump(t, engine.Store)
	now := time.Now()
	flows := []flow.Flow{{Exporter: netip.MustParseAddr("192.0.2.9"), Received: now, ExportTime: now, Start: now, End: now,
		Src: netip.MustParseAddr("192.168.88.9"), Dst: netip.MustParseAddr("198.51.100.9"), Bytes: 100, Packets: 1}}
	count := func() int64 {
		n, err := engine.Store.CountDay(ctx, flowdata.TableFlows, now)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	had := count()
	router := flowdata.NewRouter(&flowdata.Side{Store: flowdata.NewUnavailable(errors.New("connection refused"))}, nil)

	wctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := router.Write(wctx, flows); !errors.Is(err, flowdata.ErrUnavailable) {
		t.Errorf("a write that ran out of time: %v", err)
	}
	same(t, "after a write that ran out of time", dump(t, engine.Store), before)

	done := make(chan error)
	go func() { done <- router.Write(ctx, flows) }()
	time.Sleep(20 * time.Millisecond)
	router.SetActive(engine)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := count(); n != had+1 {
		t.Errorf("%d Flows stored once the engine was open, want 1", n-had)
	}
}

// holdFirstCopy restarts the rig's mover so that it stops at its first copy of a day, which
// is when the new engine is open and the Router is moving, and returns what ends it.
func holdFirstCopy(t *testing.T, r *rig) (release func()) {
	t.Helper()
	started, rel := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.mover.Close()
	r.router = flowdata.NewRouter(r.router.Active(), nil)
	r.mover = storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: r.router, Opener: func(ctx context.Context, id string) (*flowdata.Side, error) {
			s, err := r.open(ctx, id)
			if err != nil || id == storemove.Builtin {
				return s, err
			}
			return &flowdata.Side{Store: holdReplace{Store: s.Store, started: started, release: rel, once: &once}, Closer: s.Closer}, nil
		}},
		Ledger: r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	<-started
	return func() { close(rel) }
}

// The disk cap during a move whose Domain Rollups are behind the oldest raw day neither
// spins on a day the Flow Store holds back nor lists it as dropped, and says it waits.
func TestTheCapGoesPastARawDayTheMoveHoldsBack(t *testing.T) {
	r := newRig(t)
	// Domain Rollups counted through the start of today, three days of raw Flows before it.
	if _, err := r.router.BuildDomainRollups(ctx, today.Add(-time.Hour+flowdata.DomainRollupDelay)); err != nil {
		t.Fatal(err)
	}
	for d := 3; d >= 1; d-- {
		if err := r.router.Write(ctx, aBatch(d, today.AddDate(0, 0, -d).Add(6*time.Hour), 50).flows); err != nil {
			t.Fatal(err)
		}
	}
	release := holdFirstCopy(t, r)
	defer release()
	var c flowdata.Cap
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dropped, err := c.Enforce(cctx, r.router, 1, time.Now(), 0)
	if err != nil {
		t.Fatal(err)
	}
	// Yesterday ended after the counted time: it stays, and is never listed as dropped.
	held := "flows_" + today.AddDate(0, 0, -1).Format("20060102")
	if slices.Contains(dropped, held) {
		t.Errorf("the cap says it dropped %s, which the Flow Store held back", held)
	}
	if !slices.Contains(dropped, "flows_"+today.AddDate(0, 0, -2).Format("20060102")) {
		t.Errorf("the cap dropped %v, not the day Domain Rollups have counted", dropped)
	}
	if st := c.Status(); !st.Waiting || !st.Over {
		t.Errorf("status %+v: the cap should say it waits for the move and is over", st)
	}
	if days, _ := r.router.Days(ctx, flowdata.TableFlows); len(days) != 1 || !days[0].Equal(today.AddDate(0, 0, -1)) {
		t.Errorf("raw days left: %v", days)
	}
}

// Builders that have been behind for longer than the guard waits don't hold a raw day back.
func TestARawDayIsDroppedOnceTheBuildersHaveBeenBehindForLong(t *testing.T) {
	r := newRig(t)
	if _, err := r.router.BuildDomainRollups(ctx, today.AddDate(0, 0, -6)); err != nil {
		t.Fatal(err)
	}
	for d := 3; d >= 1; d-- {
		if err := r.router.Write(ctx, aBatch(d, today.AddDate(0, 0, -d).Add(6*time.Hour), 50).flows); err != nil {
			t.Fatal(err)
		}
	}
	release := holdFirstCopy(t, r)
	defer release()
	var c flowdata.Cap
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dropped, err := c.Enforce(cctx, r.router, 1, time.Now(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) == 0 {
		t.Error("the cap dropped nothing, though the builders were days behind")
	}
}
