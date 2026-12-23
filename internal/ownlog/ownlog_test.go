package ownlog_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/ownlog/ownlogtest"
)

// fakeClock moves only when a test says so.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *fakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return func() bool { c.mu.Lock(); defer c.mu.Unlock(); was := !t.stopped; t.stopped = true; return was }
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.now) {
			t.stopped = true
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.f()
	}
}

func TestLevelSwitchRevertsAfterTheDuration(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
	var changes []ownlog.Change
	s := ownlog.NewLevelSwitch(slog.LevelInfo, clock, func(c ownlog.Change) { changes = append(changes, c) })

	st := s.Set(slog.LevelDebug, 15*time.Minute, ownlog.Actor{Username: "admin"})
	if s.Var.Level() != slog.LevelDebug || !st.RevertAt.Equal(clock.now.Add(15*time.Minute)) {
		t.Fatalf("after Set: level %v, revert at %v", s.Var.Level(), st.RevertAt)
	}
	clock.Advance(14*time.Minute + 59*time.Second)
	if s.Var.Level() != slog.LevelDebug {
		t.Fatal("went back before 15 minutes")
	}
	clock.Advance(time.Second)
	if s.Var.Level() != slog.LevelInfo || !s.State().RevertAt.IsZero() {
		t.Fatalf("after 15 minutes: level %v, state %+v", s.Var.Level(), s.State())
	}
	if len(changes) != 2 || changes[0].Reverted || changes[0].Actor.Username != "admin" || changes[0].To != slog.LevelDebug ||
		!changes[1].Reverted || changes[1].From != slog.LevelDebug || changes[1].To != slog.LevelInfo || changes[1].Actor.Username != "" {
		t.Errorf("audited changes: %+v", changes)
	}
}

func TestLevelSwitchNewChangeReplacesThePendingRevert(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	n := 0
	s := ownlog.NewLevelSwitch(slog.LevelInfo, clock, func(ownlog.Change) { n++ })
	s.Set(slog.LevelDebug, 15*time.Minute, ownlog.Actor{})
	clock.Advance(10 * time.Minute)
	s.Set(slog.LevelDebug, 0, ownlog.Actor{}) // until restart
	clock.Advance(time.Hour)
	if s.Var.Level() != slog.LevelDebug || !s.State().RevertAt.IsZero() {
		t.Fatalf("until restart went back: %+v", s.State())
	}
	s.Set(slog.LevelWarn, time.Hour, ownlog.Actor{})
	s.Set(slog.LevelDebug, time.Minute, ownlog.Actor{})
	clock.Advance(time.Minute)
	if s.Var.Level() != slog.LevelInfo {
		t.Errorf("level %v, want the base after the last change's duration", s.Var.Level())
	}
	clock.Advance(time.Hour) // the replaced one-hour revert must not fire again
	if n != 5 {
		t.Errorf("%d audited changes, want 5 (four sets and one revert)", n)
	}
}

func TestSettingTheBaseLevelSchedulesNoRevert(t *testing.T) {
	s := ownlog.NewLevelSwitch(slog.LevelInfo, &fakeClock{now: time.Now()}, nil)
	if st := s.Set(slog.LevelInfo, time.Hour, ownlog.Actor{}); !st.RevertAt.IsZero() {
		t.Errorf("revert at %v for the level it already is", st.RevertAt)
	}
}

func TestHandlerMasksSecretsEverywhere(t *testing.T) {
	logger, ring, out := ownlogtest.New()
	s := ownlogtest.Secret
	logger.Info("sign-in", "password", s, "api_token", s, "Authorization", "Bearer "+s, "secret_name", s, "signing-key", s)
	logger.With("client_secret", s).Info("with attrs")
	logger.WithGroup("req").With("token", s).Info("group", "key", s, slog.Group("inner", "password", s))
	logger.Info("fine", "user", "alice", "keys_count", 3) // "keys" is a name that says secret
	for _, l := range ring.Snapshot() {
		for k, v := range l.Fields {
			if strings.Contains(v, s) {
				t.Errorf("%q: field %s = %q", l.Message, k, v)
			}
		}
	}
	if strings.Contains(out.String(), s) {
		t.Errorf("stdout has the secret: %s", out)
	}
	got := ring.Snapshot()[0].Fields
	if got["password"] != ownlog.Redacted || got["Authorization"] != ownlog.Redacted {
		t.Errorf("fields %v, want masked values", got)
	}
	if f := ring.Snapshot()[3].Fields; f["user"] != "alice" {
		t.Errorf("a harmless attribute was changed: %v", f)
	}
}

func TestHandlerFiltersByLevelAndSetsTheComponent(t *testing.T) {
	var out strings.Builder
	lv := new(slog.LevelVar)
	ring := ownlog.NewRing(100)
	h := ownlog.NewHandler(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: lv}), lv, ring, "box")
	l := slog.New(h).With("component", "collector")
	l.Debug("hidden")
	lv.Set(slog.LevelDebug)
	l.Debug("shown", "n", 3)
	lines := ring.Snapshot()
	if len(lines) != 1 || lines[0].App != "collector" || lines[0].Severity != logstore.Debug || lines[0].Fields["n"] != "3" ||
		lines[0].Host != "box" || lines[0].Source != logstore.FlowmonSource || strings.Contains(out.String(), "hidden") ||
		!strings.Contains(out.String(), "shown") {
		t.Errorf("lines %+v, stdout %q", lines, out.String())
	}
	if _, has := lines[0].Fields["component"]; has {
		t.Error("component is the line's App, not a field")
	}
}

type captureSink struct {
	mu    sync.Mutex
	lines []logstore.LogLine
	err   error
}

func (c *captureSink) Append(_ string, ls []logstore.LogLine) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.lines = append(c.lines, ls...)
	return nil
}

func TestHandlerSinkGetsBacklogThenNewRecordsButNotTheLogStoresOwn(t *testing.T) {
	lv := new(slog.LevelVar)
	h := ownlog.NewHandler(slog.NewTextHandler(&strings.Builder{}, nil), lv, ownlog.NewRing(100), "box")
	l := slog.New(h)
	l.Info("early")
	sink := &captureSink{}
	h.Attach(sink)
	l.Info("later")
	l.With("component", ownlog.LogsComponent).Error("writing logs to the Log Store failed")
	var got []string
	for _, x := range sink.lines {
		got = append(got, x.Message)
	}
	if fmt.Sprint(got) != "[early later]" {
		t.Errorf("sent %v, want [early later]", got)
	}
	sink.err = errors.New("full")
	l.Info("refused")
	if h.Dropped() != 1 {
		t.Errorf("dropped %d, want 1", h.Dropped())
	}
	h.Detach()
	l.Info("after detach")
	if len(sink.lines) != 2 {
		t.Error("a detached handler still sends")
	}
}

func fill(r *ownlog.Ring, n int, app string) {
	for i := 1; i <= n; i++ {
		r.Add(logstore.LogLine{Time: time.Date(2026, 12, 8, 10, 0, i, 0, time.UTC), Source: logstore.FlowmonSource,
			App: app, Severity: logstore.Info, Message: fmt.Sprintf("m%d", i)})
	}
}

func msgs(ls []logstore.LogLine) string {
	var m []string
	for _, l := range ls {
		m = append(m, l.Message)
	}
	return strings.Join(m, ",")
}

func TestRingKeepsTheNewestAndPages(t *testing.T) {
	r := ownlog.NewRing(5)
	fill(r, 8, "x")
	if r.Len() != 5 || !r.Wrapped() {
		t.Fatalf("len %d wrapped %v", r.Len(), r.Wrapped())
	}
	ctx := context.Background()
	p, err := r.Search(ctx, logstore.Filter{Limit: 2}, "")
	if err != nil || msgs(p.Lines) != "m8,m7" || p.Next == "" {
		t.Fatalf("page 1: %s next %q %v", msgs(p.Lines), p.Next, err)
	}
	p, _ = r.Search(ctx, logstore.Filter{Limit: 2}, p.Next)
	p2, _ := r.Search(ctx, logstore.Filter{Limit: 2}, p.Next)
	if msgs(p.Lines) != "m6,m5" || msgs(p2.Lines) != "m4" || p2.Next != "" {
		t.Errorf("pages: %s | %s next %q", msgs(p.Lines), msgs(p2.Lines), p2.Next)
	}
	if _, err := r.Search(ctx, logstore.Filter{}, "nonsense"); !errors.Is(err, logstore.ErrBadCursor) {
		t.Errorf("bad cursor gave %v", err)
	}
}

func TestRingFiltersAndFacets(t *testing.T) {
	r := ownlog.NewRing(50)
	fill(r, 3, "collector")
	fill(r, 2, "notify")
	sev := logstore.Warning
	r.Add(logstore.LogLine{Time: time.Now(), App: "notify", Severity: logstore.Warning, Message: "boom"})
	ctx := context.Background()
	p, _ := r.Search(ctx, logstore.Filter{Apps: []string{"notify"}, AtLeast: &sev}, "")
	if msgs(p.Lines) != "boom" {
		t.Errorf("got %s", msgs(p.Lines))
	}
	fs, _ := r.Facets(ctx, logstore.Filter{Apps: []string{"notify"}}, 10)
	if len(fs.Apps) != 2 || fs.Apps[0].Value != "collector" && fs.Apps[0].Value != "notify" {
		t.Errorf("apps %+v: the app facet must still offer the others", fs.Apps)
	}
	if p, _ = r.Search(ctx, logstore.Filter{Text: "BOO"}, ""); len(p.Lines) != 1 {
		t.Error("text search is not case-insensitive")
	}
	r.Add(logstore.LogLine{Time: time.Now(), App: "sources", Message: "polled", Fields: map[string]string{"kind": "AdGuard"}})
	if p, _ = r.Search(ctx, logstore.Filter{Anywhere: "adguard"}, ""); msgs(p.Lines) != "polled" {
		t.Errorf("a field's value isn't searched: got %s", msgs(p.Lines))
	}
	if p, _ = r.Search(ctx, logstore.Filter{Text: "adguard"}, ""); len(p.Lines) != 0 {
		t.Error("text searches more than the message")
	}
}

func TestRingTailFollowsAndSurvivesARestartCursor(t *testing.T) {
	r := ownlog.NewRing(5)
	fill(r, 2, "x")
	ctx := context.Background()
	first, _ := r.Tail(ctx, logstore.Filter{}, "")
	if msgs(first.Lines) != "m1,m2" {
		t.Fatalf("backlog %s", msgs(first.Lines))
	}
	fill(r, 1, "x")
	next, _ := r.Tail(ctx, logstore.Filter{}, first.Next)
	if msgs(next.Lines) != "m1" || len(next.Lines) != 1 { // the fill's first new record is called m1
		t.Fatalf("new %s", msgs(next.Lines))
	}
	again, _ := r.Tail(ctx, logstore.Filter{}, next.Next)
	if len(again.Lines) != 0 || again.Next == "" {
		t.Errorf("nothing new gave %s next %q", msgs(again.Lines), again.Next)
	}
	// A cursor from another run reads from the start of this ring.
	other := ownlog.NewRing(5)
	fill(other, 3, "y")
	stale, err := other.Tail(ctx, logstore.Filter{}, next.Next)
	if err != nil || len(stale.Lines) != 3 {
		t.Errorf("a cursor of another run gave %d lines, %v", len(stale.Lines), err)
	}
}

type brokenStore struct{ logstore.Engine }

func (brokenStore) Search(context.Context, logstore.Filter, logstore.Cursor) (logstore.Page, error) {
	return logstore.Page{}, errors.New("disk I/O error")
}

type fixedStore struct {
	logstore.Engine
	lines []logstore.LogLine
	saw   logstore.Filter
}

func (s *fixedStore) Search(_ context.Context, f logstore.Filter, _ logstore.Cursor) (logstore.Page, error) {
	s.saw = f
	return logstore.Page{Lines: s.lines}, nil
}

func TestHistoryFallsBackToTheRingWhenTheStoreIsBroken(t *testing.T) {
	r := ownlog.NewRing(10)
	fill(r, 3, "x")
	h := ownlog.History{Ring: r, Store: brokenStore{}}
	p, err := h.Search(context.Background(), logstore.Filter{Limit: 10}, "")
	if err != nil || msgs(p.Lines) != "m3,m2,m1" || p.StoreErr == nil {
		t.Errorf("lines %s err %v storeErr %v", msgs(p.Lines), err, p.StoreErr)
	}
}

func TestHistoryContinuesIntoTheStoreBelowTheRing(t *testing.T) {
	r := ownlog.NewRing(10)
	fill(r, 2, "x")
	store := &fixedStore{lines: []logstore.LogLine{{Message: "old1"}, {Message: "old0"}}}
	h := ownlog.History{Ring: r, Store: store}
	p, err := h.Search(context.Background(), logstore.Filter{Limit: 10, ExcludeSources: []string{"flowmon"}}, "")
	oldest, _ := r.Oldest()
	if err != nil || msgs(p.Lines) != "m2,m1,old1,old0" {
		t.Fatalf("lines %s, %v", msgs(p.Lines), err)
	}
	if !store.saw.To.Equal(oldest.Add(time.Microsecond)) || len(store.saw.Sources) != 1 || store.saw.Sources[0] != "flowmon" || len(store.saw.ExcludeSources) != 0 {
		t.Errorf("store asked with %+v: want records up to and including the ring's oldest microsecond, of the Flowmon source", store.saw)
	}
	// A full ring page hands over to the store on the next page.
	p, _ = h.Search(context.Background(), logstore.Filter{Limit: 2}, "")
	if msgs(p.Lines) != "m2,m1" || !strings.HasPrefix(string(p.Next), "s") {
		t.Errorf("full page: %s next %q", msgs(p.Lines), p.Next)
	}
	p, _ = h.Search(context.Background(), logstore.Filter{Limit: 2}, p.Next)
	if msgs(p.Lines) != "old1,old0" {
		t.Errorf("store page: %s", msgs(p.Lines))
	}
}

func TestHandlerMasksGroupsMoreNamesAndMapValues(t *testing.T) {
	logger, ring, out := ownlogtest.New()
	s := ownlogtest.Secret
	type creds struct{ User, Pw string }
	logger.Info("group named like a secret", slog.Group("credentials", "user", s, slog.Group("inner", "x", s)))
	logger.WithGroup("password").Info("with group", "anything", s)
	logger.WithGroup("password").With("also", s).Info("with group and attrs")
	logger.Info("more names", "db_pass", s, "dbPass", s, "pwd", s, "cookie", s, "dsn", "postgres://u:"+s+"@h/d", "community", s, "session_cookie", s)
	logger.Info("any values", "map_under_secret_name", "x", "api_secret", creds{"u", s}, "headers", map[string]string{"Authorization": s, "Accept": "json"},
		"nested", map[string]any{"a": map[string]any{"token": s, "ok": "fine"}})
	logger.Info("harmless", "bypass", "kept", "compass", "kept", "dnsBypass", "kept", "passed", "kept")
	for _, l := range ring.Snapshot() {
		for k, v := range l.Fields {
			if strings.Contains(v, s) || strings.Contains(k, s) {
				t.Errorf("%q: field %s = %q", l.Message, k, v)
			}
		}
	}
	if strings.Contains(out.String(), s) {
		t.Errorf("stdout has the secret: %s", out)
	}
	snap := ring.Snapshot()
	last := snap[len(snap)-1].Fields
	for _, k := range []string{"bypass", "compass", "dnsBypass", "passed"} {
		if last[k] != "kept" {
			t.Errorf("%s = %q, a harmless name was masked", k, last[k])
		}
	}
	if h := snap[len(snap)-2].Fields["headers"]; !strings.Contains(h, "Accept:json") || !strings.Contains(h, ownlog.Redacted) {
		t.Errorf("a map under an innocent name: %q, want its secret key masked and the rest kept", h)
	}
}

func openStore(t *testing.T) logstore.Engine {
	t.Helper()
	e, err := logduckdb.Open(context.Background(), t.TempDir()+"/logs.duckdb", logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func own(at time.Time, msg string) logstore.LogLine {
	return logstore.LogLine{Time: at, Received: at, Source: logstore.FlowmonSource, App: "x", Severity: logstore.Info, Message: msg}
}

// pages follows every page of a search and returns the messages in the order shown.
func pages(t *testing.T, h ownlog.History, limit int) []string {
	t.Helper()
	var got []string
	cur := logstore.Cursor("")
	for i := 0; i < 50; i++ {
		p, err := h.Search(context.Background(), logstore.Filter{Limit: limit}, cur)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range p.Lines {
			got = append(got, l.Message)
		}
		if p.Next == "" {
			return got
		}
		cur = p.Next
	}
	t.Fatal("never reached the last page")
	return nil
}

// Records that share the oldest ring record's microsecond are neither lost nor shown twice.
func TestHistoryKeepsRecordsOfTheRingsOldestMicrosecond(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	// The Log Store has everything; the ring holds only the last two records, which share
	// their microsecond with "same-1" that the ring already dropped.
	var all []logstore.LogLine
	for i, m := range []string{"old", "same-1", "same-2", "same-3", "new"} {
		when := at.Add(time.Duration(i) * time.Second)
		switch {
		case strings.HasPrefix(m, "same"):
			when = at.Add(10 * time.Second)
		case m == "new":
			when = at.Add(20 * time.Second)
		}
		all = append(all, own(when, m))
	}
	if err := store.Append(ctx, all); err != nil {
		t.Fatal(err)
	}
	r := ownlog.NewRing(3)
	for _, l := range all[2:] { // same-2, same-3, new
		r.Add(l)
	}
	got := pages(t, ownlog.History{Ring: r, Store: store}, 100)
	if fmt.Sprint(got) != "[new same-3 same-2 same-1 old]" {
		t.Errorf("history %v, want [new same-3 same-2 same-1 old]: same-1 shares the oldest ring microsecond and must not be lost, nor same-2 and same-3 repeated", got)
	}
	// Small pages see the same.
	if got := pages(t, ownlog.History{Ring: r, Store: store}, 2); fmt.Sprint(got) != "[new same-3 same-2 same-1 old]" {
		t.Errorf("small pages: %v", got)
	}
}

// A cursor the ring no longer holds (it wrapped, or Flowmon restarted) continues in the
// Log Store below its time: no repeats, nothing newer.
func TestHistoryContinuesFromAStaleCursor(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var all []logstore.LogLine
	for i := 1; i <= 10; i++ {
		all = append(all, own(at.Add(time.Duration(i)*time.Second), fmt.Sprintf("m%d", i)))
	}
	if err := store.Append(ctx, all); err != nil {
		t.Fatal(err)
	}
	r := ownlog.NewRing(4)
	for _, l := range all[:8] {
		r.Add(l)
	}
	h := ownlog.History{Ring: r, Store: store}
	first, _ := h.Search(ctx, logstore.Filter{Limit: 2}, "") // m8 m7, cursor at m6
	if fmt.Sprint(msgs(first.Lines)) != "m8,m7" {
		t.Fatalf("first page %s", msgs(first.Lines))
	}
	// The ring moves on and drops the cursor's record.
	for _, l := range all[8:] {
		r.Add(l)
	}
	next, err := h.Search(ctx, logstore.Filter{Limit: 3}, first.Next)
	if err != nil || msgs(next.Lines) != "m6,m5,m4" {
		t.Errorf("wrapped past the cursor: %s, %v; want m6,m5,m4 from the Log Store, none newer", msgs(next.Lines), err)
	}
	// After a restart the ring is another one: the cursor still names a time.
	restarted := ownlog.History{Ring: ownlog.NewRing(4), Store: store}
	restarted.Ring.Add(own(at.Add(time.Hour), "after the restart"))
	next, err = restarted.Search(ctx, logstore.Filter{Limit: 3}, first.Next)
	if err != nil || msgs(next.Lines) != "m6,m5,m4" {
		t.Errorf("cursor of an earlier run: %s, %v; want m6,m5,m4 (from its time down) and not the new record", msgs(next.Lines), err)
	}
}

func TestRingStaysUnderItsByteBudgetAndOneBigRecordCannotPinMemory(t *testing.T) {
	r := ownlog.NewRingBytes(1000, 10_000)
	for i := 0; i < 100; i++ {
		r.Add(logstore.LogLine{Time: time.Now(), Message: strings.Repeat("x", 500)})
	}
	if n := r.Len(); n < 5 || n > 20 {
		t.Errorf("ring holds %d records of ~800 bytes under a 10,000 byte budget", n)
	}
	r.Add(logstore.LogLine{Time: time.Now(), Message: strings.Repeat("y", 50_000)})
	if r.Len() != 1 {
		t.Errorf("a record over the budget leaves %d records, want only itself", r.Len())
	}
}

func TestHandlerTruncatesHugeValues(t *testing.T) {
	logger, ring, out := ownlogtest.New()
	logger.Info(strings.Repeat("m", 20_000), "stack", strings.Repeat("s", 100_000))
	l := ring.Snapshot()[0]
	if len(l.Message) > 9_000 || len(l.Fields["stack"]) > 3_000 || !strings.HasSuffix(l.Fields["stack"], "[truncated]") {
		t.Errorf("message %d bytes, stack %d bytes", len(l.Message), len(l.Fields["stack"]))
	}
	if !strings.Contains(out.String(), strings.Repeat("s", 100_000)) {
		t.Error("stdout lost the full value")
	}
}

// A record logged while Attach runs lands in the sink once: in the backlog or directly.
func TestAttachWhileLoggingSendsEachRecordOnce(t *testing.T) {
	for round := 0; round < 20; round++ {
		lv := new(slog.LevelVar)
		h := ownlog.NewHandler(slog.NewTextHandler(&strings.Builder{}, nil), lv, ownlog.NewRing(10_000), "box")
		l := slog.New(h)
		sink := &captureSink{}
		stop := make(chan struct{})
		done := make(chan int)
		go func() {
			n := 0
			for {
				select {
				case <-stop:
					done <- n
					return
				default:
					l.Info(fmt.Sprintf("r%d", n))
					n++
				}
			}
		}()
		time.Sleep(time.Millisecond)
		h.Attach(sink)
		time.Sleep(time.Millisecond)
		close(stop)
		n := <-done
		seen := map[string]int{}
		for _, x := range sink.lines {
			seen[x.Message]++
		}
		if len(seen) != n {
			t.Fatalf("round %d: sink got %d distinct of %d records", round, len(seen), n)
		}
		for m, c := range seen {
			if c != 1 {
				t.Fatalf("round %d: %s sent %d times", round, m, c)
			}
		}
	}
}

// deadEngine is a Log Store whose server is away.
type deadEngine struct{ logstore.Engine }

func (deadEngine) Append(context.Context, []logstore.LogLine) error {
	return fmt.Errorf("%w: connection refused", logstore.ErrNoAnswer)
}

// While the Log Store is away, its queue logs that through the same handler that feeds the
// queue. Those records must not end up in the queue, and once the queue is full Flowmon's
// other records are counted and kept in memory, without waiting.
func TestAnOutageOfTheLogStoreDoesNotFillItsQueue(t *testing.T) {
	ring := ownlog.NewRing(100)
	level := &slog.LevelVar{}
	level.Set(slog.LevelDebug)
	h := ownlog.NewHandler(slog.NewTextHandler(io.Discard, nil), level, ring, "host")
	log := slog.New(h)
	q := logstore.NewQueue(deadEngine{}, logstore.QueueOptions{Capacity: 5, Logger: log.With("component", ownlog.LogsComponent)})
	h.Attach(q)
	log.Info("one")
	said := func() int {
		n := 0
		for _, l := range ring.Snapshot() {
			if l.App == ownlog.LogsComponent {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(5 * time.Second); said() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the outage was never logged")
		}
	}
	time.Sleep(time.Second) // a few more tries
	if got := q.Stats().Queued; got != 1 || said() != 1 {
		t.Errorf("%d lines queued and %d records about the outage, want 1 and 1", got, said())
	}
	for range 10 {
		log.Warn("more")
	}
	if got := q.Stats().Queued; got != 5 || h.Dropped() != 6 {
		t.Errorf("%d lines queued and %d dropped, want 5 and 6", got, h.Dropped())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := q.Close(ctx); !errors.Is(err, logstore.ErrLost) {
		t.Errorf("Close: %v", err)
	}
}
