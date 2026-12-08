package ownlog_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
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
	if !store.saw.To.Equal(oldest) || len(store.saw.Sources) != 1 || store.saw.Sources[0] != "flowmon" || len(store.saw.ExcludeSources) != 0 {
		t.Errorf("store asked with %+v: want records before the ring's oldest, of the Flowmon source", store.saw)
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
