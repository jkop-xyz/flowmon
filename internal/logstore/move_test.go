package logstore_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	logclickhouse "github.com/jkop-xyz/flowmon/internal/logstore/clickhouse"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
	"github.com/jkop-xyz/flowmon/internal/logstore/logstoretest"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

type memLedger struct {
	mu sync.Mutex
	st storemove.State
}

func (l *memLedger) Move(_ context.Context, store string) (storemove.State, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.st.Store == "" {
		return storemove.State{Store: store, Active: storemove.Builtin, Copied: map[time.Time]int64{}}, nil
	}
	c := l.st
	c.Copied = map[time.Time]int64{}
	for k, v := range l.st.Copied {
		c.Copied[k] = v
	}
	return c, nil
}
func (l *memLedger) SaveMove(_ context.Context, s storemove.State) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.st = s
	l.st.Copied = map[time.Time]int64{}
	for k, v := range s.Copied {
		l.st.Copied[k] = v
	}
	return nil
}
func (l *memLedger) SaveCopied(_ context.Context, _ string, d time.Time, n int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.st.Copied[d] = n
	return nil
}

// rig is a Log Store that moves between two DuckDB files, as a stand-in for any two engines.
type rig struct {
	t        *testing.T
	dir      string
	ledger   *memLedger
	router   *logstore.Router
	mover    *storemove.Mover
	failOpen atomic.Bool
	// chValues, when set, is the ClickHouse database the engine "ch" is.
	chValues storeengine.Values
}

func (r *rig) open(ctx context.Context, id string) (logstore.Engine, error) {
	if id == "ch" {
		e, err := logclickhouse.Open(ctx, r.chValues)
		if err != nil {
			return nil, err
		}
		return e, nil
	}
	if id != storemove.Builtin && r.failOpen.Load() {
		return nil, errors.New("connection refused")
	}
	e, err := logduckdb.Open(ctx, filepath.Join(r.dir, id+".duckdb"), logduckdb.Options{})
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (r *rig) boot() {
	ctx := context.Background()
	active, _ := storemove.ActiveID(ctx, r.ledger, "logs")
	e, err := r.open(ctx, active)
	if err != nil {
		r.t.Fatal(err)
	}
	r.router = logstore.NewRouter(e, nil)
	r.mover = storemove.New("logs", storemove.Options{
		Subject: logstore.MoveSubject{Router: r.router, Opener: r.open},
		Ledger:  r.ledger, Label: "Log Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := r.mover.Resume(ctx); err != nil {
		r.t.Fatal(err)
	}
}

// stop is a restart: the mover stops, the engines close, and boot opens them again.
func (r *rig) stop() {
	r.mover.Close()
	r.router.Close()
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, dir: t.TempDir(), ledger: &memLedger{}}
	r.boot()
	t.Cleanup(func() { r.mover.Close(); r.router.Close() })
	return r
}

var base = time.Now().UTC().Truncate(24 * time.Hour)

func line(day int, i int) logstore.LogLine {
	return logstore.LogLine{Time: base.AddDate(0, 0, -day).Add(time.Duration(i) * time.Second), Received: base, Source: "s", Host: "h",
		Severity: logstore.Info, Message: fmt.Sprintf("d%d line %d", day, i)}
}

func (r *rig) fill(days, per int) {
	for d := days; d >= 1; d-- {
		var b []logstore.LogLine
		for i := 0; i < per; i++ {
			b = append(b, line(d, i))
		}
		if err := r.router.Append(context.Background(), b); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) waitPhase(p storemove.Phase) storemove.Status {
	r.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if s := r.mover.Status(); s.Phase == p {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("never reached %s: %+v", p, r.mover.Status())
	return storemove.Status{}
}

// counts reads every day's count straight from the engine at id.
func (r *rig) counts(id string) map[time.Time]int64 {
	e, err := logduckdb.Open(context.Background(), filepath.Join(r.dir, id+".duckdb"), logduckdb.Options{})
	if err != nil {
		r.t.Fatal(err)
	}
	defer e.Close()
	return dayCounts(r.t, e)
}

func dayCounts(t *testing.T, e logstore.Engine) map[time.Time]int64 {
	out := map[time.Time]int64{}
	days, err := e.Days(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range days {
		n, _ := e.CountDay(context.Background(), d)
		out[d] = n
	}
	return out
}

func TestRouterPassesTheSuite(t *testing.T) {
	logstoretest.Run(t, func(t *testing.T) logstore.Engine {
		e, err := logduckdb.Open(context.Background(), filepath.Join(t.TempDir(), "l.duckdb"), logduckdb.Options{})
		if err != nil {
			t.Fatal(err)
		}
		r := logstore.NewRouter(e, nil)
		t.Cleanup(func() { r.Close() })
		return r
	})
}

func TestMoveWithLinesArrivingAndRestarts(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.fill(10, 200)
	before, err := r.router.Search(ctx, logstore.Filter{Limit: 50}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	// Lines keep arriving, into today and into old days, through two restarts.
	var wrote atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var router atomic.Pointer[logstore.Router]
	router.Store(r.router)
	var mu sync.RWMutex
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			mu.RLock()
			err := router.Load().Append(ctx, []logstore.LogLine{line(0, 1000+i), line(1+i%10, 5000+i)})
			mu.RUnlock()
			if err == nil {
				wrote.Add(2)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	for i := 0; i < 2; i++ {
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		r.stop()
		r.boot()
		router.Store(r.router)
		mu.Unlock()
	}
	r.waitPhase(storemove.Switched)
	close(stop)
	wg.Wait()
	s := r.mover.Status()
	if s.Active != "new" || s.Old != storemove.Builtin {
		t.Fatalf("status %+v", s)
	}
	time.Sleep(20 * time.Millisecond)
	if got := dayCounts(t, r.router); len(got) != 11 {
		t.Fatalf("%d days", len(got))
	}
	// After the switch both files hold the same, and the old one stops getting lines.
	oldCounts := r.counts(storemove.Builtin)
	newCounts := dayCounts(t, r.router)
	for d, n := range newCounts {
		if oldCounts[d] > n {
			t.Errorf("%s: old %d new %d", d, oldCounts[d], n)
		}
	}
	var total int64
	for _, n := range newCounts {
		total += n
	}
	if total != 10*200+wrote.Load() {
		t.Errorf("total %d, want %d: lines were lost or doubled", total, 10*200+wrote.Load())
	}
	after, _ := r.router.Search(ctx, logstore.Filter{Limit: 50, To: base.AddDate(0, 0, -1)}, "")
	_ = before
	if len(after.Lines) != 50 {
		t.Errorf("search found %d", len(after.Lines))
	}
	if _, err := r.mover.DeleteOld(ctx); err != nil {
		t.Fatal(err)
	}
	if r.mover.Status().Phase != storemove.Idle {
		t.Errorf("%+v", r.mover.Status())
	}
	if c := r.counts(storemove.Builtin); len(c) != 0 {
		t.Errorf("old copy still has %v", c)
	}
}

func TestEveryDayEqualAfterAQuietMove(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.fill(30, 50)
	before := dayCounts(t, r.router)
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(storemove.Switched)
	if got := r.counts("new"); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatalf("new %v want %v", got, before)
	}
}

func TestMoveWaitsForAnUnreachableTargetAndWritesGoOn(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.fill(3, 20)
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	r.stop()
	r.failOpen.Store(true)
	r.boot()
	if err := r.router.Append(ctx, []logstore.LogLine{line(0, 1)}); err != nil {
		t.Fatalf("a write to the source failed while the target is down: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if s := r.mover.Status(); s.Phase != storemove.Moving || s.Waiting == "" {
		t.Fatalf("%+v", s)
	}
	r.failOpen.Store(false)
	r.waitPhase(storemove.Switched)
	if n, _ := r.router.CountDay(ctx, base); n != 1 {
		t.Errorf("the line written while the target was down is missing: %d", n)
	}
}

func TestPauseKeepsWritingToBoth(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.fill(5, 20)
	if err := r.mover.Pause(ctx); !errors.Is(err, storemove.ErrNotMoving) {
		t.Fatal(err)
	}
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	if err := r.mover.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.mover.Start(ctx, "other"); !errors.Is(err, storemove.ErrBusy) {
		t.Fatalf("%v", err)
	}
	r.stop()
	r.boot()
	if s := r.mover.Status(); s.Phase != storemove.Paused && s.Phase != storemove.Switched {
		t.Fatalf("a pause was lost over a restart: %+v", s)
	}
	_ = r.mover.Continue(ctx)
	r.waitPhase(storemove.Switched)
	if err := r.mover.Start(ctx, "third"); !errors.Is(err, storemove.ErrOldCopy) {
		t.Fatalf("%v", err)
	}
	if err := r.mover.Start(ctx, storemove.Builtin); err != nil {
		t.Fatalf("moving back onto the old copy: %v", err)
	}
	r.waitPhase(storemove.Switched)
	if s := r.mover.Status(); s.Active != storemove.Builtin || s.Old != "new" {
		t.Fatalf("%+v", s)
	}
}

// The Log Store moves from DuckDB to a real ClickHouse and back while lines keep arriving
// and Flowmon restarts, and every day holds the same on both engines afterwards.
func TestMoveToClickHouseAndBack(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.chValues = clickhousetest.NewDatabase(t)
	r.fill(12, 300)
	searchAll := func() []string {
		var out []string
		var cur logstore.Cursor
		for {
			p, err := r.router.Search(ctx, logstore.Filter{Limit: 500}, cur)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range p.Lines {
				out = append(out, l.Time.Format(time.RFC3339Nano)+" "+l.Message)
			}
			if p.Next == "" {
				return out
			}
			cur = p.Next
		}
	}
	before := searchAll()
	for _, target := range []string{"ch", storemove.Builtin} {
		if err := r.mover.Start(ctx, target); err != nil {
			t.Fatal(err)
		}
		stop := make(chan struct{})
		var wg sync.WaitGroup
		var mu sync.RWMutex
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				mu.RLock()
				_ = r.router.Append(ctx, []logstore.LogLine{line(0, 100000+i)})
				mu.RUnlock()
				time.Sleep(2 * time.Millisecond)
			}
		}()
		for i := 0; i < 2; i++ {
			time.Sleep(40 * time.Millisecond)
			mu.Lock()
			r.stop()
			r.boot()
			mu.Unlock()
		}
		r.waitPhase(storemove.Switched)
		close(stop)
		wg.Wait()
		old := r.mover.Status().Old
		if _, err := r.mover.DeleteOld(ctx); err != nil {
			t.Fatal(err)
		}
		_ = old
		// What the logs showed before is all still there; the new lines came on top.
		after := searchAll()
		seen := map[string]bool{}
		for _, l := range after {
			seen[l] = true
		}
		for _, l := range before {
			if !seen[l] {
				t.Fatalf("after moving to %s the Logs page lost %q", target, l)
			}
		}
		before = after
	}
	chDay := func() map[time.Time]int64 {
		e, err := logclickhouse.Open(ctx, r.chValues)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		return dayCounts(t, e)
	}
	if got := chDay(); len(got) != 0 {
		t.Errorf("the old copy on ClickHouse still has %v", got)
	}
}

// hangingEngine is an engine whose Append never answers: a host that went dark.
type hangingEngine struct{ logstore.Engine }

func (hangingEngine) Append(ctx context.Context, _ []logstore.LogLine) error {
	<-ctx.Done()
	return ctx.Err()
}

func newDuck(t *testing.T) logstore.Engine {
	t.Helper()
	e, err := logduckdb.Open(context.Background(), filepath.Join(t.TempDir(), "l.duckdb"), logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

// A new engine that stops answering must not slow the old one: writes to it have a short
// limit, and after a failure it is left alone, so the Queue's only writer keeps going.
func TestADeadTargetNeverStallsWritesToTheOldEngine(t *testing.T) {
	ctx := context.Background()
	defer logstore.SetTargetLimits(100*time.Millisecond, time.Minute)()
	src := newDuck(t)
	router := logstore.NewRouter(src, nil)
	beginDual(t, router, hangingEngine{newDuck(t)}, storemove.NewGate())
	began := time.Now()
	for i := 0; i < 200; i++ {
		if err := router.Append(ctx, []logstore.LogLine{line(0, i)}); err != nil {
			t.Fatal(err)
		}
	}
	// One write paid the limit; the other 199 didn't wait at all.
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("200 writes took %v with a dead target", took)
	}
	if n, _ := src.CountDay(ctx, base); n != 200 {
		t.Fatalf("the old engine holds %d of 200 lines", n)
	}
}

func messages(t *testing.T, e logstore.Engine, day time.Time) map[string]int {
	t.Helper()
	out := map[string]int{}
	for l, err := range e.ExportDay(context.Background(), day) {
		if err != nil {
			t.Fatal(err)
		}
		out[l.Message]++
	}
	return out
}

func TestCancelStopsTheMoveAndTheNextOneStartsOver(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.fill(6, 50)
	if err := r.mover.Cancel(ctx); !errors.Is(err, storemove.ErrNotMoving) {
		t.Fatalf("%v", err)
	}
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	if err := r.mover.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.mover.Cancel(ctx); err != nil {
		t.Fatal(err)
	}
	if s := r.mover.Status(); s.Phase != storemove.Idle || s.Target != "" || s.Active != storemove.Builtin {
		t.Fatalf("%+v", s)
	}
	// Lines written now go to the old engine only.
	if err := r.router.Append(ctx, []logstore.LogLine{line(0, 9999)}); err != nil {
		t.Fatal(err)
	}
	// A restart doesn't bring the move back.
	r.stop()
	r.boot()
	if s := r.mover.Status(); s.Phase != storemove.Idle {
		t.Fatalf("a cancelled move came back: %+v", s)
	}
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(storemove.Switched)
	if n, _ := r.router.CountDay(ctx, base); n != 1 {
		t.Errorf("today holds %d lines, want the 1 written during the cancel", n)
	}
}

// A Tail cursor from before the Log Store switched engines is refused as stale, not read
// by the new engine.
func TestTailCursorFromBeforeASwitchIsStale(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.fill(2, 10)
	p, err := r.router.Tail(ctx, logstore.Filter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.router.Tail(ctx, logstore.Filter{}, p.Next); err != nil {
		t.Fatalf("a fresh cursor: %v", err)
	}
	sp, err := r.router.Search(ctx, logstore.Filter{Limit: 5}, "")
	if err != nil || sp.Next == "" {
		t.Fatalf("search: %v %q", err, sp.Next)
	}
	if _, err := r.router.Search(ctx, logstore.Filter{Limit: 5}, sp.Next); err != nil {
		t.Fatalf("a fresh search cursor: %v", err)
	}
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(storemove.Switched)
	if _, err := r.router.Tail(ctx, logstore.Filter{}, p.Next); !errors.Is(err, logstore.ErrStaleCursor) {
		t.Fatalf("after the switch: %v", err)
	}
	if _, err := r.router.Search(ctx, logstore.Filter{}, sp.Next); !errors.Is(err, logstore.ErrStaleCursor) || !errors.Is(err, logstore.ErrBadCursor) {
		t.Fatalf("a search cursor after the switch: %v", err)
	}
	if _, err := r.router.Tail(ctx, logstore.Filter{}, "x"); !errors.Is(err, logstore.ErrBadCursor) {
		t.Fatalf("a bad cursor: %v", err)
	}
	if p, err = r.router.Tail(ctx, logstore.Filter{}, ""); err != nil || len(p.Lines) == 0 {
		t.Fatalf("a new tail: %v %d", err, len(p.Lines))
	}
}

// Progress never shows more days copied than there are to copy, and nothing before the
// first count of the days.
func TestProgressStaysWithinTheCurrentPlan(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.fill(12, 100)
	if err := r.mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	for r.mover.Status().Phase == storemove.Moving {
		if s := r.mover.Status(); s.DaysCopied > s.DaysTotal {
			t.Fatalf("%d of %d days copied", s.DaysCopied, s.DaysTotal)
		}
		time.Sleep(time.Millisecond)
	}
}

// copyHooks drive a copy by hand: ExportDay waits before it reads, and ImportDay waits
// after the day is in, so a test writes while the copy is at each stage and nothing
// depends on how fast the machine is. The channels are nil to not wait.
type copyHooks struct {
	exportStarted chan struct{} // closed when ExportDay is about to read
	releaseExport chan struct{} // ExportDay reads once this is closed
	imported      chan struct{} // closed when ImportDay has put the day in
	releaseImport chan struct{} // ImportDay returns once this is closed
}

func newHooks() *copyHooks {
	return &copyHooks{make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})}
}

type gatedEngine struct {
	logstore.Engine
	h *copyHooks
}

func (g gatedEngine) ExportDay(ctx context.Context, day time.Time) iter.Seq2[logstore.LogLine, error] {
	return func(yield func(logstore.LogLine, error) bool) {
		close(g.h.exportStarted)
		<-g.h.releaseExport
		for l, err := range g.Engine.ExportDay(ctx, day) {
			if !yield(l, err) {
				return
			}
		}
	}
}

func (g gatedEngine) ImportDay(ctx context.Context, day time.Time, lines iter.Seq2[logstore.LogLine, error]) (int64, error) {
	n, err := g.Engine.ImportDay(ctx, day, lines)
	close(g.h.imported)
	<-g.h.releaseImport
	return n, err
}

// heldAppend is an engine whose Append says it was called and then waits to be released, or
// for its context.
type heldAppend struct {
	logstore.Engine
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *heldAppend) Append(ctx context.Context, b []logstore.LogLine) error {
	h.once.Do(func() { close(h.entered) })
	select {
	case <-h.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return h.Engine.Append(ctx, b)
}

// within fails the test if f, a write, doesn't finish: it would wait for something the
// test releases only later. The limit is far above what a write takes.
func within(t *testing.T, what string, f func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("%s waited for the copy", what)
	}
}

func receiveWithin(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(20 * time.Second):
		t.Fatalf("never reached: %s", what)
	}
}

func beginDual(t *testing.T, r *logstore.Router, target logstore.Engine, g *storemove.Gate) {
	t.Helper()
	if err := r.BeginDual(context.Background(), target, g); err != nil {
		t.Fatal(err)
	}
}

func appendLines(t *testing.T, r *logstore.Router, day, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		within(t, "a write", func() error {
			return r.Append(context.Background(), []logstore.LogLine{line(day, i), line(2, 20000+i)})
		})
	}
}

// While today is copied, writes to the old engine don't wait for it, and every line written
// meanwhile ends up once, and only once, in the new engine: those written after the cut but
// before the export is read are in the export, those written after the day is in are kept
// and written afterwards. The copy is held at each stage by hand, so nothing depends on speed.
func TestWritesDontWaitForACopyOfToday(t *testing.T) {
	ctx := context.Background()
	src, dst := newDuck(t), newDuck(t)
	router := logstore.NewRouter(src, nil)
	var seed []logstore.LogLine
	for i := 0; i < 3000; i++ {
		seed = append(seed, line(0, i))
	}
	if err := router.Append(ctx, seed); err != nil {
		t.Fatal(err)
	}
	beginDual(t, router, dst, storemove.NewGate())
	h := newHooks()
	copied := make(chan error, 1)
	go func() {
		_, err := logstore.MoveSubject{Router: router}.CopyDay(ctx, gatedEngine{src, h}, gatedEngine{dst, h}, base)
		copied <- err
	}()
	receiveWithin(t, h.exportStarted, "the export") // the day is cut
	appendLines(t, router, 0, 10000, 40)            // after the cut, before the export is read
	close(h.releaseExport)
	receiveWithin(t, h.imported, "the day imported")
	appendLines(t, router, 0, 20000, 40) // after the day is in
	close(h.releaseImport)
	if err := <-copied; err != nil {
		t.Fatal(err)
	}
	appendLines(t, router, 0, 30000, 10) // after the copy: written straight to the new engine

	want, got := messages(t, src, base), messages(t, dst, base)
	if len(want) != 3000+90 {
		t.Fatalf("old engine holds %d lines of today, want %d", len(want), 3000+90)
	}
	if len(got) != len(want) {
		t.Fatalf("new engine holds %d lines of today, old one %d", len(got), len(want))
	}
	for m, n := range got {
		if n != 1 || want[m] != 1 {
			t.Fatalf("%q is %d times in the new engine and %d in the old", m, n, want[m])
		}
	}
	// The other day was kept and written in order, too.
	if n, _ := dst.CountDay(ctx, base.AddDate(0, 0, -2)); n != 90 {
		t.Errorf("another day holds %d lines in the new engine, want 90", n)
	}
}

// The limit is on the lines waiting for the new engine, not on all that arrived during the
// copy: a round of writes empties the buffer while lines go on arriving.
func TestTheBufferLimitCountsWhatWaitsNotWhatArrived(t *testing.T) {
	ctx := context.Background()
	defer logstore.SetMaxBuffered(3000)()
	src, dst := newDuck(t), newDuck(t)
	router := logstore.NewRouter(src, nil)
	beginDual(t, router, dst, storemove.NewGate())
	h := newHooks()
	close(h.releaseExport)
	target := &heldAppend{Engine: gatedEngine{dst, h}, entered: make(chan struct{}), release: make(chan struct{})}
	copied := make(chan error, 1)
	go func() {
		_, err := logstore.MoveSubject{Router: router}.CopyDay(ctx, gatedEngine{src, h}, target, base)
		copied <- err
	}()
	receiveWithin(t, h.imported, "the day imported")
	// 2,500 lines wait while the day is in, under the limit of 3,000.
	for i := 0; i < 25; i++ {
		within(t, "a write", func() error { return router.Append(ctx, batchOf(i*100, 100)) })
	}
	close(h.releaseImport)
	// The first round takes them and is writing to the new engine, which is held.
	receiveWithin(t, target.entered, "the first round of writes")
	// 2,500 more arrive meanwhile: 5,000 in all, over the limit, but never more than 2,500 waiting.
	for i := 25; i < 50; i++ {
		within(t, "a write", func() error { return router.Append(ctx, batchOf(i*100, 100)) })
	}
	close(target.release)
	if err := <-copied; err != nil {
		t.Fatalf("the copy failed with 5,000 lines arriving over a limit of 3,000 waiting: %v", err)
	}
	if got, want := messages(t, dst, base), messages(t, src, base); len(got) != 5000 || len(want) != 5000 {
		t.Fatalf("new engine holds %d lines, old one %d, want 5000", len(got), len(want))
	}
}

func batchOf(from, n int) []logstore.LogLine {
	out := make([]logstore.LogLine, n)
	for i := range out {
		out[i] = line(0, from+i)
	}
	return out
}

// Cancelling stops a copy that is writing to a new engine that doesn't answer, instead of
// waiting out the write's own limit.
func TestCancelReachesTheWritesOfACopy(t *testing.T) {
	src, dst := newDuck(t), newDuck(t)
	router := logstore.NewRouter(src, nil)
	beginDual(t, router, dst, storemove.NewGate())
	h := newHooks()
	close(h.releaseExport)
	target := &heldAppend{Engine: gatedEngine{dst, h}, entered: make(chan struct{}), release: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := logstore.MoveSubject{Router: router}.CopyDay(ctx, src, target, base)
		done <- err
	}()
	receiveWithin(t, h.imported, "the day imported")
	appendLines(t, router, 0, 0, 5)
	close(h.releaseImport)
	receiveWithin(t, target.entered, "the write to the new engine")
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the copy succeeded against a new engine that never answers")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the copy kept waiting after it was cancelled")
	}
}

// Retention drops a day while another is copied: the new engine is busy importing, so the
// drop doesn't wait for it, doesn't count as the engine failing, and the day it left is for
// the mover's count check.
func TestADropDuringACopyDoesNotWaitOrBackOffTheTarget(t *testing.T) {
	ctx := context.Background()
	defer logstore.SetTargetLimits(300*time.Millisecond, time.Minute)()
	src, dst := newDuck(t), newDuck(t)
	router := logstore.NewRouter(src, nil)
	old := base.AddDate(0, 0, -3)
	if err := router.Append(ctx, []logstore.LogLine{{Time: old.Add(time.Hour), Received: old, Source: "s", Severity: logstore.Info, Message: "old"}, line(0, 1)}); err != nil {
		t.Fatal(err)
	}
	beginDual(t, router, dst, storemove.NewGate())
	h := newHooks()
	copied := make(chan error, 1)
	go func() {
		_, err := logstore.MoveSubject{Router: router}.CopyDay(ctx, gatedEngine{src, h}, gatedEngine{dst, h}, base)
		copied <- err
	}()
	// The new engine is importing (its export is being read), so a drop to it would wait.
	receiveWithin(t, h.exportStarted, "the export")
	within(t, "the drop", func() error { return router.DropDay(ctx, old) })
	close(h.releaseExport)
	receiveWithin(t, h.imported, "the day imported")
	close(h.releaseImport)
	if err := <-copied; err != nil {
		t.Fatal(err)
	}
	// The new engine wasn't written off: a line now reaches it.
	if err := router.Append(ctx, []logstore.LogLine{line(0, 2)}); err != nil {
		t.Fatal(err)
	}
	if n, _ := dst.CountDay(ctx, base); n != 2 {
		t.Errorf("the new engine holds %d lines of today, want 2", n)
	}
}

// slowDropEngine drops a day slowly, like a DuckDB drop with its CHECKPOINT.
type slowDropEngine struct{ logstore.Engine }

func (s slowDropEngine) DropDay(ctx context.Context, d time.Time) error {
	time.Sleep(300 * time.Millisecond)
	return s.Engine.DropDay(ctx, d)
}

// Retention's DropDay, the mover's final hold on writes and the Queue's Append can't wait
// on each other: HoldAll waits for the drop, the drop must not wait for the Append that
// waits behind HoldAll.
func TestDropDayHoldAllAndAppendDontDeadlock(t *testing.T) {
	ctx := context.Background()
	r := logstore.NewRouter(slowDropEngine{newDuck(t)}, nil)
	g := storemove.NewGate()
	beginDual(t, r, newDuck(t), g)
	old := time.Now().UTC().AddDate(0, 0, -40).Truncate(24 * time.Hour)
	go func() { _ = r.DropDay(ctx, old) }() // the Keeper
	time.Sleep(50 * time.Millisecond)
	held := make(chan error, 1)
	hctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	go func() { // the mover's final check
		rel, err := g.HoldAll(hctx)
		if err == nil {
			rel()
		}
		held <- err
	}()
	time.Sleep(50 * time.Millisecond)
	appended := make(chan error, 1)
	go func() { // the Queue's writer
		appended <- r.Append(ctx, []logstore.LogLine{line(0, 1)})
	}()
	if err := <-held; err != nil {
		t.Fatalf("HoldAll never got the writes to stop: %v", err)
	}
	select {
	case err := <-appended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Append never finished")
	}
}

// A connection removed while a move opens it fails the start, and nothing is left in use.
func TestStartFailsForAConnectionRemovedWhileItOpens(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	m := storemove.New("logs", storemove.Options{
		Subject: logstore.MoveSubject{Router: r.router, Opener: r.open},
		Ledger:  r.ledger, Label: "Log Store",
		Exists: func(context.Context, string) bool { return false },
	})
	defer m.Close()
	if err := m.Start(ctx, "new"); !errors.Is(err, storemove.ErrOpen) {
		t.Fatalf("%v", err)
	}
	if m.Uses("new") || m.Status().Opening != "" || m.Status().Target != "" {
		t.Fatalf("the connection is still in use: %+v", m.Status())
	}
}

// The mover counts days as equal once it has compared them, so an Append that was under way
// when a move began or resumed, and goes to the old engine alone, must land before that.
// Cancel doesn't wait for it.
func TestAMoveWaitsForAnAppendUnderWay(t *testing.T) {
	ctx := context.Background()
	old := &heldAppend{Engine: newDuck(t), entered: make(chan struct{}), release: make(chan struct{})}
	r := logstore.NewRouter(old, nil)
	appended := make(chan error, 1)
	go func() { appended <- r.Append(ctx, []logstore.LogLine{line(0, 1)}) }()
	receiveWithin(t, old.entered, "the Append")

	cancelled, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err := r.BeginDual(cancelled, newDuck(t), storemove.NewGate()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a move began beside an Append that writes to the old engine alone: %v", err)
	}
	r.CancelDual()

	began := make(chan error, 1)
	target := newDuck(t)
	go func() { began <- r.BeginDual(ctx, target, storemove.NewGate()) }()
	time.Sleep(50 * time.Millisecond)
	close(old.release)
	for what, ch := range map[string]chan error{"the Append": appended, "BeginDual": began} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never ended", what)
		}
	}
	appendLines(t, r, 0, 2, 1)
	if got := len(messages(t, target, base)); got != 1 {
		t.Errorf("the new engine has %d lines of what came after the move began, want 1", got)
	}
}

// refusing is an engine whose Append fails.
type refusing struct{ logstore.Engine }

func (refusing) Append(context.Context, []logstore.LogLine) error { return errors.New("injected") }

// An Append that waited for the final check, and is let go after the switch, belongs to the
// new engine alone: when that fails to store it, the Queue has to hear of it.
func TestAnAppendLetGoAfterTheSwitchReportsTheNewEnginesFailure(t *testing.T) {
	ctx := context.Background()
	old := newDuck(t)
	r := logstore.NewRouter(old, nil)
	g := storemove.NewGate()
	beginDual(t, r, refusing{newDuck(t)}, g)
	release, err := g.HoldAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	appended := make(chan error, 1)
	go func() { appended <- r.Append(ctx, []logstore.LogLine{line(0, 1)}) }()
	time.Sleep(50 * time.Millisecond) // it waits for the hold by now
	r.Promote()
	release()
	if err := <-appended; err == nil {
		t.Error("the line is on neither engine that serves, and the Append said it was stored")
	}
	if got := len(messages(t, old, base)); got != 0 {
		t.Errorf("the old copy got %d lines after the switch", got)
	}
}

// A delete that waits while the mover holds the writes and switches deletes from the engine
// that serves afterwards.
func TestDeleteLinesDuringTheSwitchGoesToTheNewEngine(t *testing.T) {
	ctx := context.Background()
	old, next := newDuck(t), newDuck(t)
	for _, e := range []logstore.Engine{old, next} {
		if err := e.Append(ctx, []logstore.LogLine{line(0, 1)}); err != nil {
			t.Fatal(err)
		}
	}
	r := logstore.NewRouter(old, nil)
	g := storemove.NewGate()
	beginDual(t, r, next, g)
	release, err := g.HoldAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		n   int64
		err error
	}
	deleted := make(chan result, 1)
	go func() {
		n, err := r.DeleteLines(ctx, logstore.Filter{Sources: []string{line(0, 1).Source}})
		deleted <- result{n, err}
	}()
	select {
	case d := <-deleted:
		t.Fatalf("deleted %d lines (%v) while writes were held", d.n, d.err)
	case <-time.After(100 * time.Millisecond):
	}
	r.Promote()
	release()
	if d := <-deleted; d.err != nil || d.n != 1 {
		t.Errorf("deleted %d lines (%v), want 1", d.n, d.err)
	}
	if b, err := r.Count(ctx, logstore.Filter{}, 0); err != nil || len(b) != 1 || b[0].Count != 0 {
		t.Errorf("lines still served: %v (%v)", b, err)
	}
}
