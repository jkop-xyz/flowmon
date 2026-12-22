package logstore_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// awayEngine is an engine on a server that can go away. Like the ClickHouse engine it
// stores a batch once per batch ID.
type awayEngine struct {
	logstore.Engine // where lines go, or nil to keep them in stored only

	mu     sync.Mutex
	fail   error // what Append returns, while set
	late   bool  // store the batch although Append fails
	tries  int
	ids    map[string]bool
	stored []string
}

var errAway = fmt.Errorf("%w: dial tcp 192.0.2.7:9000: connection refused", logstore.ErrRetry)

func (e *awayEngine) set(fail error, late bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fail, e.late = fail, late
}

func (e *awayEngine) Append(ctx context.Context, b []logstore.LogLine) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tries++
	if e.fail != nil && !e.late {
		return e.fail
	}
	if id := logstore.BatchID(ctx); id == "" || !e.ids[id] {
		if e.Engine != nil {
			if err := e.Engine.Append(ctx, b); err != nil {
				return err
			}
		}
		if e.ids == nil {
			e.ids = map[string]bool{}
		}
		e.ids[id] = true
		for _, l := range b {
			e.stored = append(e.stored, l.Message)
		}
	}
	return e.fail
}

func (e *awayEngine) got() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.stored)
}

func (e *awayEngine) tried() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tries
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never happened: " + what)
		}
	}
}

func fastRetries(t *testing.T) {
	t.Cleanup(logstore.SetRetryLimits(time.Millisecond, 5*time.Millisecond, 50*time.Millisecond))
}

func one(msg string) []logstore.LogLine { return []logstore.LogLine{{Message: msg}} }

// The engine goes away: what was accepted waits, the queue fills and refuses, and once the
// engine is back exactly the accepted lines are stored, in order.
func TestQueueKeepsAcceptedLinesWhileTheEngineIsAway(t *testing.T) {
	fastRetries(t)
	eng := &awayEngine{fail: errAway}
	q := logstore.NewQueue(logstore.NewRouter(eng, quiet()), logstore.QueueOptions{Capacity: 50, BatchLines: 7, Logger: quiet()})
	var accepted []string
	refused := 0
	for i := range 80 {
		m := fmt.Sprint("line ", i)
		switch err := q.Append("a", one(m)); {
		case err == nil:
			accepted = append(accepted, m)
		case errors.Is(err, logstore.ErrFull):
			refused++
		default:
			t.Fatal(err)
		}
	}
	waitFor(t, "a few tries", func() bool { return eng.tried() > 5 })
	if len(accepted) != 50 || refused != 30 {
		t.Errorf("accepted %d and refused %d, want 50 and 30", len(accepted), refused)
	}
	if st := q.Stats(); st.Queued != 50 || !errors.Is(st.Retrying, logstore.ErrRetry) {
		t.Errorf("stats = %+v, want 50 queued and why the engine fails", st)
	}
	eng.set(nil, false)
	waitFor(t, "an empty queue", func() bool { return q.Stats().Queued == 0 })
	if st := q.Stats(); st.Retrying != nil {
		t.Errorf("still failing after it recovered: %v", st.Retrying)
	}
	if got := eng.got(); !slices.Equal(got, accepted) {
		t.Errorf("stored %v, want %v", got, accepted)
	}
	if c := q.Counts()["a"]; c != (logstore.SourceCounts{Accepted: 50, Refused: 30}) {
		t.Errorf("counts = %+v", c)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Error(err)
	}
}

// A batch the engine refuses for good is dropped and counted, and the next one is stored.
func TestQueueDropsWhatARetryCannotFix(t *testing.T) {
	fastRetries(t)
	eng := &awayEngine{fail: errors.New("Not enough privileges")}
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: quiet()})
	if err := q.Append("a", one("refused")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the drop", func() bool { return q.Counts()["a"].Failed == 1 })
	eng.set(nil, false)
	if err := q.Append("a", one("stored")); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := eng.got(); !slices.Equal(got, []string{"stored"}) || eng.tried() != 2 {
		t.Errorf("stored %v in %d tries", got, eng.tried())
	}
}

// Large lines fill the queue by what they take in memory, long before their number does. A
// batch over the limit still gets in when nothing else waits.
func TestQueueIsBoundedInBytes(t *testing.T) {
	fastRetries(t)
	eng := &awayEngine{fail: errAway}
	q := logstore.NewQueue(eng, logstore.QueueOptions{MaxBytes: 1 << 20, Logger: quiet()})
	defer q.Close(context.Background())
	big := []logstore.LogLine{{Fields: map[string]string{"dump": strings.Repeat("x", 300<<10)}}}
	n := 0
	for q.Append("a", big) == nil {
		n++
	}
	if n != 3 {
		t.Errorf("%d lines of 300 KiB in a queue of 1 MiB, want 3", n)
	}
	if err := q.Append("a", big); !errors.Is(err, logstore.ErrFull) {
		t.Errorf("err = %v, want ErrFull", err)
	}
	eng.set(nil, false)
	waitFor(t, "an empty queue", func() bool { return q.Stats().Queued == 0 })
	if err := q.Append("a", []logstore.LogLine{{Message: strings.Repeat("x", 2<<20)}}); err != nil {
		t.Errorf("a line over the limit in an empty queue: %v", err)
	}
}

// Closing with the engine away ends soon and says how many lines are lost.
func TestQueueCloseGivesUpOnAnEngineThatIsAway(t *testing.T) {
	fastRetries(t)
	eng := &awayEngine{fail: errAway}
	q := logstore.NewQueue(eng, logstore.QueueOptions{BatchLines: 2, Logger: quiet()})
	for range 7 {
		if err := q.Append("a", one("x")); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	err := q.Close(context.Background())
	if !errors.Is(err, logstore.ErrLost) || !strings.Contains(err.Error(), "7 lines") || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("err = %v, want ErrLost with the count and the reason", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Close took %s", took)
	}
}

// Closing while the engine comes back stores what is left.
func TestQueueCloseStoresWhatIsLeftWhenTheEngineComesBack(t *testing.T) {
	t.Cleanup(logstore.SetRetryLimits(time.Millisecond, 5*time.Millisecond, 10*time.Second))
	eng := &awayEngine{fail: errAway}
	q := logstore.NewQueue(eng, logstore.QueueOptions{BatchLines: 2, Logger: quiet()})
	for range 7 {
		_ = q.Append("a", one("x"))
	}
	time.AfterFunc(50*time.Millisecond, func() { eng.set(nil, false) })
	if err := q.Close(context.Background()); err != nil || len(eng.got()) != 7 {
		t.Errorf("%d lines stored, err %v", len(eng.got()), err)
	}
}

// An engine that hangs is broken off when Close runs out of time, and the lines it was
// asked to store are among those reported as lost.
func TestQueueCloseBreaksOffAHangingEngine(t *testing.T) {
	q := logstore.NewQueue(hangingEngine{}, logstore.QueueOptions{BatchLines: 2, Logger: quiet()})
	for range 5 {
		_ = q.Append("a", one("x"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := q.Close(ctx); !errors.Is(err, logstore.ErrLost) || !strings.Contains(err.Error(), "5 lines") {
		t.Errorf("err = %v, want 5 lines lost", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("Close took %s", took)
	}
}

// The Log Store gets another engine while the writer waits to try again: the next try goes
// to that one.
func TestRetryGoesToTheEngineActiveThen(t *testing.T) {
	fastRetries(t)
	old, next := &awayEngine{fail: errAway}, &awayEngine{}
	r := logstore.NewRouter(old, quiet())
	q := logstore.NewQueue(r, logstore.QueueOptions{Logger: quiet()})
	if err := q.Append("a", one("x")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a try on the old engine", func() bool { return old.tried() > 0 })
	r.SetActive(next)
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := next.got(); !slices.Equal(got, []string{"x"}) || len(old.got()) != 0 {
		t.Errorf("new engine has %v, old one %v", got, old.got())
	}
}

// During a move the old engine stores a batch and its answer is lost. The mover could copy
// the day with that batch in it and switch before the Queue tries again, and the new engine
// would then get the batch twice. So the switch waits for that try.
func TestMoveDoesNotSwitchBetweenALostAnswerAndTheRetry(t *testing.T) {
	ctx := context.Background()
	open := func(name string) logstore.Engine {
		e, err := logduckdb.Open(ctx, filepath.Join(t.TempDir(), name), logduckdb.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	old, target := &awayEngine{Engine: open("old.duckdb")}, open("new.duckdb")
	r := logstore.NewRouter(old, quiet())
	t.Cleanup(func() { r.Close() })
	if err := r.Append(ctx, []logstore.LogLine{line(0, 1), line(1, 2)}); err != nil {
		t.Fatal(err)
	}
	old.set(fmt.Errorf("%w (%w): EOF", logstore.ErrRetry, logstore.ErrMaybeStored), true)
	batch := []logstore.LogLine{line(0, 3), line(1, 4)}
	id := logstore.WithBatchID(ctx, "b")
	if err := r.Append(id, batch); !errors.Is(err, logstore.ErrRetry) {
		t.Fatal(err)
	}
	m := storemove.New("logs", storemove.Options{
		Subject: logstore.MoveSubject{Router: r, Opener: func(context.Context, string) (logstore.Engine, error) { return target, nil }},
		Ledger:  &memLedger{}, Label: "Log Store", Retry: 5 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	t.Cleanup(m.Close)
	if err := m.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a pass of the move", func() bool { return m.Status().Waiting != "" || m.Status().Phase == storemove.Switched })
	time.Sleep(100 * time.Millisecond)
	if p := m.Status().Phase; p != storemove.Moving {
		t.Errorf("phase %s while the batch is unsettled", p)
	}
	old.set(nil, false)
	if err := r.Append(id, batch); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the switch", func() bool { return m.Status().Phase == storemove.Switched })
	for _, day := range []int{0, 1} {
		if n, err := r.CountDay(ctx, base.AddDate(0, 0, -day)); err != nil || n != 2 {
			t.Errorf("day %d has %d lines on the new engine, %v; want 2", day, n, err)
		}
	}
}
