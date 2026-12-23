package logstore_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// serverEngine keeps lines in memory and behaves like an engine on a server: it stores each
// day of a batch whole, and once per batch ID, whatever it then answers.
type serverEngine struct {
	logstore.Engine
	mu     sync.Mutex
	days   map[time.Time][]logstore.LogLine
	tokens map[string][]time.Time
	// fail decides how an Append fails, and how many of the batch's days are stored first.
	fail  func(b []logstore.LogLine, days int) (stored int, err error)
	tries int
	most  int // lines in the largest batch
}

func newServer() *serverEngine {
	return &serverEngine{days: map[time.Time][]logstore.LogLine{}, tokens: map[string][]time.Time{}}
}

func (e *serverEngine) Name() string { return "server" }
func (e *serverEngine) Close() error { return nil }

func (e *serverEngine) set(fail func(b []logstore.LogLine, days int) (int, error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fail = fail
}

func (e *serverEngine) Append(ctx context.Context, b []logstore.LogLine) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tries++
	e.most = max(e.most, len(b))
	var ds []time.Time
	for _, l := range b {
		if d := logstore.Day(l.Time); !slices.Contains(ds, d) {
			ds = append(ds, d)
		}
	}
	n, err := len(ds), error(nil)
	if e.fail != nil {
		if s, ferr := e.fail(b, len(ds)); ferr != nil {
			n, err = s, ferr
		}
	}
	id := logstore.BatchID(ctx)
	for _, d := range ds[:n] {
		if id != "" && slices.Contains(e.tokens[id], d) {
			continue
		}
		e.tokens[id] = append(e.tokens[id], d)
		for _, l := range b {
			if logstore.Day(l.Time).Equal(d) {
				e.days[d] = append(e.days[d], l)
			}
		}
	}
	return err
}

func (e *serverEngine) StoredDays(_ context.Context, id string) ([]time.Time, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.tokens[id]), nil
}

func (e *serverEngine) Days(context.Context) ([]time.Time, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []time.Time
	for d := range e.days {
		out = append(out, d)
	}
	return out, nil
}

func (e *serverEngine) CountDay(_ context.Context, d time.Time) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return int64(len(e.days[d])), nil
}

func (e *serverEngine) ExportDay(_ context.Context, d time.Time) iter.Seq2[logstore.LogLine, error] {
	return func(y func(logstore.LogLine, error) bool) {
		e.mu.Lock()
		ls := slices.Clone(e.days[d])
		e.mu.Unlock()
		for _, l := range ls {
			if !y(l, nil) {
				return
			}
		}
	}
}

func (e *serverEngine) ImportDay(_ context.Context, d time.Time, in iter.Seq2[logstore.LogLine, error]) (int64, error) {
	var ls []logstore.LogLine
	for l, err := range in {
		if err != nil {
			return 0, err
		}
		ls = append(ls, l)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.days[d] = ls
	return int64(len(ls)), nil
}

// counts is how often each message is stored.
func (e *serverEngine) counts() map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]int{}
	for _, ls := range e.days {
		for _, l := range ls {
			out[l.Message]++
		}
	}
	return out
}

func (e *serverEngine) tried() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tries
}

// numbered are n lines over three days, named by their number.
func numbered(from, n int) []logstore.LogLine {
	var out []logstore.LogLine
	for i := range n {
		out = append(out, logstore.LogLine{Time: base.Add(-time.Duration(i%3) * 24 * time.Hour), Message: fmt.Sprint(from + i)})
	}
	return out
}

func wantOnce(t *testing.T, e *serverEngine, n int, except ...string) {
	t.Helper()
	got := e.counts()
	for i := range n {
		m, want := fmt.Sprint(i), 1
		if slices.Contains(except, m) {
			want = 0
		}
		if got[m] != want {
			t.Errorf("line %s is stored %d times, want %d", m, got[m], want)
		}
	}
}

var (
	errRefused = errors.New("code: 241, message: memory limit exceeded")
	errPartly  = fmt.Errorf("%w: code: 243, message: not enough space", logstore.ErrMaybeStored)
	errLost    = fmt.Errorf("%w (%w): EOF", logstore.ErrNoAnswer, logstore.ErrMaybeStored)
)

// A server that can't take more than a few lines at once, and stores some days of what it
// refuses, gets smaller batches. Every line is stored once.
func TestABatchTheServerKeepsRefusingIsCut(t *testing.T) {
	fastRetries(t)
	eng := newServer()
	eng.fail = func(b []logstore.LogLine, days int) (int, error) {
		if len(b) > 7 {
			return days / 2, errPartly
		}
		return 0, nil
	}
	q := logstore.NewQueue(logstore.NewRouter(eng, quiet()), logstore.QueueOptions{Logger: quiet()})
	if err := q.Append("a", numbered(0, 100)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "an empty queue", func() bool { return q.Stats().Queued == 0 })
	wantOnce(t, eng, 100)
	if c := q.Counts()["a"]; c.Failed != 0 {
		t.Errorf("counts = %+v", c)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Error(err)
	}
}

// Batches are cut by what their lines take, within one sender's batch too.
func TestBatchesAreBoundedInBytes(t *testing.T) {
	eng := newServer()
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: quiet()})
	ls := numbered(0, 40)
	for i := range ls {
		ls[i].Fields = map[string]string{"dump": strings.Repeat("x", 1<<20)}
	}
	if err := q.Append("a", ls); err != nil {
		t.Fatal(err)
	}
	if err := q.Append("a", numbered(40, 3)); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, eng, 43)
	if eng.most > 8 {
		t.Errorf("a batch of %d lines of 1 MiB, want at most 8 MiB", eng.most)
	}
}

// One line the server never takes doesn't hold up the others: it is dropped and counted once
// they are in. With nothing else to store there is no telling, and it waits.
func TestALineTheServerNeverTakesIsDroppedOnceOthersGoIn(t *testing.T) {
	fastRetries(t)
	eng := newServer()
	eng.fail = func(b []logstore.LogLine, _ int) (int, error) {
		if slices.ContainsFunc(b, func(l logstore.LogLine) bool { return l.Message == "0" || l.Message == "7" || l.Message == "8" }) {
			return 0, errRefused
		}
		return 0, nil
	}
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: quiet()})
	if err := q.Append("a", numbered(0, 1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "many tries", func() bool { return eng.tried() > 20 })
	if c, st := q.Counts()["a"], q.Stats(); c.Failed != 0 || !errors.Is(st.Retrying, errRefused) {
		t.Errorf("a line alone: %+v, %+v; want it to wait and the reason", c, st)
	}
	if err := q.Append("a", numbered(1, 29)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a few more batches", func() bool {
		_ = q.Append("b", one("more"))
		return q.Counts()["a"].Failed == 3
	})
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, eng, 30, "0", "7", "8")
	if c := q.Counts(); c["a"].Failed != 3 || c["b"].Failed != 0 {
		t.Errorf("counts = %+v", c)
	}
}

// A line the engine finds wrong itself is dropped at once, and only that line.
func TestAnInvalidLineIsDroppedAlone(t *testing.T) {
	eng := newServer()
	eng.fail = func(b []logstore.LogLine, _ int) (int, error) {
		if slices.ContainsFunc(b, func(l logstore.LogLine) bool { return l.Message == "11" }) {
			return 0, fmt.Errorf("%w: no", logstore.ErrInvalidLine)
		}
		return 0, nil
	}
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: quiet()})
	_ = q.Append("a", numbered(0, 30))
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, eng, 30, "11")
	if c := q.Counts()["a"]; c.Failed != 1 {
		t.Errorf("counts = %+v", c)
	}
}

// A store that refuses every line, for example because its table is gone, loses none.
func TestABrokenStoreLosesNothing(t *testing.T) {
	fastRetries(t)
	for _, broken := range []error{errRefused, errPartly, errLost, errAway} {
		eng := newServer()
		eng.fail = func([]logstore.LogLine, int) (int, error) { return 0, broken }
		q := logstore.NewQueue(eng, logstore.QueueOptions{Capacity: 60, BatchLines: 10, Logger: quiet()})
		for i := range 6 {
			if err := q.Append("a", numbered(i*10, 10)); err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, "every line tried", func() bool { return eng.tried() > 200 })
		if err := q.Append("a", one("x")); !errors.Is(err, logstore.ErrFull) {
			t.Errorf("%v: a new line: %v, want ErrFull", broken, err)
		}
		if c, st := q.Counts()["a"], q.Stats(); c.Failed != 0 || st.Queued != 60 || !errors.Is(st.Retrying, broken) {
			t.Errorf("%v: %+v, %+v", broken, c, st)
		}
		eng.set(nil)
		waitFor(t, "an empty queue", func() bool { return q.Stats().Queued == 0 })
		wantOnce(t, eng, 60)
		_ = q.Close(context.Background())
	}
}

// Failures of every kind at random, with a server that can't take large batches and lines it
// never takes: each other line is stored once.
func TestRandomFailuresStoreEachLineOnce(t *testing.T) {
	t.Cleanup(logstore.SetRetryLimits(20*time.Microsecond, 100*time.Microsecond, 10*time.Second))
	for seed := range 200 {
		rnd := rand.New(rand.NewSource(int64(seed)))
		most, never := 1+rnd.Intn(30), fmt.Sprint(rnd.Intn(400))
		eng := newServer()
		eng.fail = func(b []logstore.LogLine, days int) (int, error) {
			switch {
			case slices.ContainsFunc(b, func(l logstore.LogLine) bool { return l.Message == never }):
				return 0, errRefused
			case len(b) > most:
				return rnd.Intn(days + 1), errPartly
			}
			switch rnd.Intn(8) {
			case 0:
				return 0, errAway
			case 1:
				return rnd.Intn(days + 1), errLost
			case 2:
				return rnd.Intn(days + 1), errPartly
			}
			return 0, nil
		}
		q := logstore.NewQueue(eng, logstore.QueueOptions{BatchLines: 25, Logger: quiet()})
		for n := 0; n < 400; n += 10 {
			if err := q.Append("a", numbered(n, 10)); err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, "the last line", func() bool {
			if q.Stats().Queued == 0 {
				return true
			}
			_ = q.Append("b", one("more"))
			return false
		})
		wantOnce(t, eng, 400, never)
		if c := q.Counts(); c["a"].Failed != 1 || c["b"].Failed != 0 || t.Failed() {
			t.Fatalf("seed %d: counts = %+v", seed, c)
		}
		_ = q.Close(context.Background())
	}
}

// lostClaim is an engine whose database another Flowmon took over.
type lostClaim struct{ *serverEngine }

func (lostClaim) Unavailable() error {
	return fmt.Errorf("%w: taken over", logstore.ErrUnavailable)
}

// When the engine can't be used any more, what waits is kept, for another engine, and senders
// are told to come back.
func TestAnEngineThatIsTakenOverKeepsWhatWaits(t *testing.T) {
	fastRetries(t)
	eng, next := newServer(), newServer()
	eng.fail = func([]logstore.LogLine, int) (int, error) { return 0, errors.New("taken over") }
	r := logstore.NewRouter(eng, quiet())
	q := logstore.NewQueue(r, logstore.QueueOptions{Logger: quiet()})
	if err := q.Append("a", numbered(0, 20)); err != nil {
		t.Fatal(err)
	}
	r.SetActive(lostClaim{eng})
	waitFor(t, "many tries", func() bool { return eng.tried() > 40 })
	if err := q.Append("a", one("x")); !errors.Is(err, logstore.ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
	if c := q.Counts()["a"]; c.Failed != 0 {
		t.Errorf("counts = %+v", c)
	}
	r.SetActive(next)
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, next, 20)
}

// A server that hangs is reported while the try still runs.
func TestStatsReportATryThatHangs(t *testing.T) {
	t.Cleanup(logstore.SetSlowTry(20 * time.Millisecond))
	q := logstore.NewQueue(hangingEngine{}, logstore.QueueOptions{Logger: quiet()})
	_ = q.Append("a", one("x"))
	waitFor(t, "the report", func() bool { return errors.Is(q.Stats().Retrying, logstore.ErrNoAnswer) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = q.Close(ctx)
}

// A sender that waits for room is not refused until it gives up.
func TestWaitingIsNotCountedAsRefused(t *testing.T) {
	fastRetries(t)
	q := logstore.NewQueue(&awayEngine{fail: errAway}, logstore.QueueOptions{Capacity: 1, Logger: quiet()})
	defer q.Close(context.Background())
	_ = q.Append("a", one("x"))
	for range 5 {
		if err := q.Offer("a", one("y")); !errors.Is(err, logstore.ErrFull) {
			t.Fatal(err)
		}
	}
	if c := q.Counts()["a"]; c.Refused != 0 {
		t.Errorf("refused %d while it waits", c.Refused)
	}
	_ = q.Append("a", one("y"))
	if c := q.Counts()["a"]; c.Refused != 1 {
		t.Errorf("refused %d after it gave up, want 1", c.Refused)
	}
}

func startMove(t *testing.T, r *logstore.Router, target logstore.Engine) *storemove.Mover {
	t.Helper()
	m := storemove.New("logs", storemove.Options{
		Subject: logstore.MoveSubject{Router: r, Opener: func(context.Context, string) (logstore.Engine, error) { return target, nil }},
		Ledger:  &memLedger{}, Label: "Log Store", Retry: time.Millisecond, CloseDelay: time.Millisecond, Logger: quiet(),
	})
	t.Cleanup(m.Close)
	if err := m.Start(context.Background(), "new"); err != nil {
		t.Fatal(err)
	}
	return m
}

func switched(m *storemove.Mover) func() bool {
	return func() bool { return m.Status().Phase == storemove.Switched }
}

// Moves under a stream of lines while the old engine fails at random, is too small, stores
// parts of batches and loses answers: each line is on the new engine once.
func TestMoveFromAFailingEngineStoresEachLineOnce(t *testing.T) {
	t.Cleanup(logstore.SetRetryLimits(200*time.Microsecond, time.Millisecond, 10*time.Second))
	for seed := range 60 {
		rnd := rand.New(rand.NewSource(int64(seed)))
		old, next := newServer(), newServer()
		old.fail = func(b []logstore.LogLine, days int) (int, error) {
			if len(b) > 9 {
				return rnd.Intn(days + 1), errPartly
			}
			switch rnd.Intn(5) {
			case 0:
				return 0, errAway
			case 1:
				return rnd.Intn(days + 1), errLost
			case 2:
				return rnd.Intn(days + 1), errPartly
			}
			return 0, nil
		}
		r := logstore.NewRouter(old, quiet())
		q := logstore.NewQueue(r, logstore.QueueOptions{BatchLines: 12, Logger: quiet()})
		n := 0
		send := func() {
			k := 1 + n%4
			if err := q.Append("a", numbered(n, k)); err != nil {
				t.Fatal(err)
			}
			n += k
		}
		for range 20 {
			send()
		}
		m := startMove(t, r, next)
		for i := 0; !switched(m)() && i < 4000; i++ {
			send()
			time.Sleep(min(100*time.Microsecond*time.Duration(1+i/10), 5*time.Millisecond))
		}
		if !switched(m)() {
			t.Fatalf("seed %d never switched: %+v", seed, m.Status())
		}
		if err := q.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		if wantOnce(t, next, n); t.Failed() {
			t.Fatal("seed ", seed)
		}
	}
}

// The old engine loses an answer and is then away for longer than a move waits. The wait
// counts from the last try without an answer, so the first try after the outage still comes
// before the switch.
func TestMoveWaitsForTheFirstTryAfterALongOutage(t *testing.T) {
	t.Cleanup(logstore.SetRetryLimits(50*time.Millisecond, 50*time.Millisecond, time.Second))
	t.Cleanup(logstore.SetSettleWait(400 * time.Millisecond))
	old, next := newServer(), newServer()
	r := logstore.NewRouter(old, quiet())
	old.fail = func(_ []logstore.LogLine, days int) (int, error) { return days, errLost }
	q := logstore.NewQueue(r, logstore.QueueOptions{Logger: quiet()})
	_ = q.Append("a", numbered(0, 1))
	waitFor(t, "the lost answer", func() bool { return old.tried() > 0 })
	old.set(func([]logstore.LogLine, int) (int, error) { return 0, errAway })
	time.Sleep(600 * time.Millisecond)
	m := startMove(t, r, next)
	time.Sleep(100 * time.Millisecond)
	if switched(m)() {
		t.Error("switched while the batch is unsettled")
	}
	old.set(nil)
	waitFor(t, "the switch", switched(m))
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, next, 1)
}

// An engine that answers but stays broken, such as one with a full disk, can be moved away
// from after a while.
func TestMoveAwayFromAnEngineThatStaysBroken(t *testing.T) {
	t.Cleanup(logstore.SetRetryLimits(10*time.Millisecond, 10*time.Millisecond, time.Second))
	t.Cleanup(logstore.SetSettleWait(100 * time.Millisecond))
	old, next := newServer(), newServer()
	old.fail = func([]logstore.LogLine, int) (int, error) { return 0, errPartly }
	r := logstore.NewRouter(old, quiet())
	q := logstore.NewQueue(r, logstore.QueueOptions{Logger: quiet()})
	_ = q.Append("a", numbered(0, 1))
	waitFor(t, "a try", func() bool { return old.tried() > 0 })
	waitFor(t, "the switch", switched(startMove(t, r, next)))
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantOnce(t, next, 1)
}
