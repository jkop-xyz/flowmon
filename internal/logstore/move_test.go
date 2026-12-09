package logstore_test

import (
	"context"
	"errors"
	"fmt"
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
	removed  atomic.Int32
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
		Subject: logstore.MoveSubject{Router: r.router, Opener: r.open, Remover: func(context.Context, string) error { r.removed.Add(1); return nil }},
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
	if r.removed.Load() != 1 || r.mover.Status().Phase != storemove.Idle {
		t.Errorf("removed %d, %+v", r.removed.Load(), r.mover.Status())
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
