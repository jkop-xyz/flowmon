package duckdb

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

type settings map[string]string

func (s settings) Setting(_ context.Context, key string) (string, bool, error) {
	v, ok := s[key]
	return v, ok, nil
}

func (s settings) SetSettings(_ context.Context, values map[string]string) error {
	maps.Copy(s, values)
	maps.DeleteFunc(s, func(_, v string) bool { return v == "" })
	return nil
}

// failsOnce is an engine whose first delete fails.
type failsOnce struct {
	*Engine
	failed bool
}

func (f *failsOnce) DeleteLines(ctx context.Context, lines logstore.Filter) (int64, error) {
	if !f.failed {
		f.failed = true
		return 0, errors.New("the server went away")
	}
	return f.Engine.DeleteLines(ctx, lines)
}

// The lines of a deleted Data Source go, all of them and no others, whatever fails or
// restarts between, and also those that were still in the write queue.
func TestPurgeOfADeletedSource(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	line := func(source string, at time.Time) logstore.LogLine {
		return logstore.LogLine{Time: at, Source: source, Message: "m"}
	}
	add := func(lines ...logstore.LogLine) {
		t.Helper()
		if err := e.Append(ctx, lines); err != nil {
			t.Fatal(err)
		}
	}
	left := func() map[string]int64 {
		t.Helper()
		counts, err := e.CountBy(ctx, logstore.Filter{}, logstore.Group{Column: "source"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for _, c := range counts {
			out[c.Value] = c.Count
		}
		return out
	}
	// A sender's clock may be ahead.
	add(line("gone", now.AddDate(0, 0, -20)), line("gone", now), line("gone", now.Add(30*time.Hour)), line("kept", now))

	state := settings{}
	purges, err := logstore.LoadPurges(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := purges.Wait(ctx, "never asked"); !errors.Is(err, logstore.ErrNoPurge) {
		t.Errorf("waiting for a delete that nobody asked for: %v", err)
	}
	if _, err := purges.AddSource(ctx, logstore.FlowmonSource, now); !errors.Is(err, logstore.ErrBadFilter) {
		t.Errorf("Flowmon's own lines can be purged: %v", err)
	}
	id, err := purges.AddSource(ctx, "gone", now)
	if err != nil {
		t.Fatal(err)
	}
	engine := &failsOnce{Engine: e}
	keeper := func(p *logstore.Purges) *logstore.Keeper {
		return &logstore.Keeper{Engine: engine, Purges: p, RetentionDays: func() int { return 365 }, Now: func() time.Time { return now },
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	}
	once := func(p *logstore.Purges) {
		t.Helper()
		if err := keeper(p).Once(ctx); err != nil {
			t.Fatal(err)
		}
	}
	once(purges)
	ended, cancel := context.WithCancel(ctx)
	cancel()
	if _, done, err := purges.Wait(ended, id); err != nil || done || left()["gone"] != 3 {
		t.Fatalf("a delete that failed counts as done; left %v", left())
	}

	// Restarted, it goes on.
	if purges, err = logstore.LoadPurges(ctx, state); err != nil {
		t.Fatal(err)
	}
	once(purges)
	if got := left(); !maps.Equal(got, map[string]int64{"kept": 1}) {
		t.Fatalf("left %v, want only the other Data Source's line", got)
	}
	if n, done, err := purges.Wait(ended, id); err != nil || !done || n != 3 {
		t.Errorf("deleted %d lines, done %v; want 3", n, done)
	}

	add(line("gone", now)) // was in the write queue
	now = now.Add(10 * time.Minute)
	once(purges)
	if len(state) == 0 {
		t.Error("the purge ended in a pass that still found lines")
	}
	now = now.Add(10 * time.Minute)
	once(purges)
	if got := left(); got["gone"] != 0 || len(state) != 0 {
		t.Errorf("left %v, still asked for: %v", got, state)
	}
}

// Some lines of a Data Source that goes on collecting are deleted once: what arrives later
// stays, also when it matches. The Filter is the same after a restart.
func TestPurgeOfSomeLines(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	line := func(at time.Time, s logstore.Severity, msg string) logstore.LogLine {
		return logstore.LogLine{Time: at, Source: "router", Severity: s, Message: msg, Fields: map[string]string{"topics": "dns,packet"}}
	}
	if err := e.Append(ctx, []logstore.LogLine{line(now, logstore.Debug, "old debug"), line(now, logstore.Error, "old error"), line(now.Add(time.Minute), logstore.Debug, "new debug")}); err != nil {
		t.Fatal(err)
	}
	state := settings{}
	purges, err := logstore.LoadPurges(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	debug := logstore.Debug
	id, err := purges.Add(ctx, logstore.Filter{Sources: []string{"router"}, AtMost: &debug, Fields: map[string]string{"topics": "dns,packet"},
		Origin: logstore.Origin{Hosts: []string{""}, Senders: []string{""}}}, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := purges.Add(ctx, logstore.Filter{Hosts: []string{"x"}}, now); !errors.Is(err, logstore.ErrBadFilter) {
		t.Errorf("a delete without a Data Source: %v", err)
	}
	if purges, err = logstore.LoadPurges(ctx, state); err != nil {
		t.Fatal(err)
	}
	k := &logstore.Keeper{Engine: e, Purges: purges, RetentionDays: func() int { return 365 }, Now: func() time.Time { return now }, Logger: slog.New(slog.DiscardHandler)}
	if err := k.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if n, done, err := purges.Wait(ctx, id); err != nil || !done || n != 1 || len(state) != 0 {
		t.Errorf("deleted %d lines, done %v, still asked for %v; want 1", n, done, state)
	}
	p, err := e.Search(ctx, logstore.Filter{}, "")
	if err != nil || len(p.Lines) != 2 || p.Lines[0].Message != "new debug" || p.Lines[1].Message != "old error" {
		t.Errorf("left %v (%v), want the new line and the error", p.Lines, err)
	}
}

// Run doesn't wait for its next round.
func TestRunPurgesAtOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Append(ctx, []logstore.LogLine{{Time: time.Now(), Source: "gone", Message: "m"}}); err != nil {
		t.Fatal(err)
	}
	purges, err := logstore.LoadPurges(ctx, settings{})
	if err != nil {
		t.Fatal(err)
	}
	k := &logstore.Keeper{Engine: e, Purges: purges, RetentionDays: func() int { return 365 }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	running, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); k.Run(running, time.Hour) }()
	id, err := purges.AddSource(ctx, "gone", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n, done, err := purges.Wait(ctx, id); err != nil || !done || n != 1 {
		t.Errorf("deleted %d lines, done %v; want 1", n, done)
	}
	stop()
	<-ended
}

// Deleted lines give their space back at once, not when DuckDB next happens to checkpoint.
func TestDeleteLinesFreesTheirSpace(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for b := range 20 {
		batch := make([]logstore.LogLine, 5000)
		for i := range batch {
			batch[i] = logstore.LogLine{Time: now, Source: "gone", Message: rand.Text() + rand.Text()}
		}
		batch[b].Source = "kept"
		if err := e.Append(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	before, err := e.Disk(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.DeleteLines(ctx, logstore.Filter{Sources: []string{"gone"}}); err != nil || n != 20*4999 {
		t.Fatalf("deleted %d lines (%v)", n, err)
	}
	if after, err := e.Disk(ctx); err != nil || after.Used > before.Used/2 {
		t.Errorf("%d bytes used after the delete (%v), %d before", after.Used, err, before.Used)
	}
	if n, err := e.CountDay(ctx, now); err != nil || n != 20 {
		t.Errorf("%d lines left (%v), want the 20 of the other source", n, err)
	}
	// A day before today that is emptied is no day any more.
	old := now.AddDate(-1, 0, 0)
	if err := e.Append(ctx, []logstore.LogLine{{Time: old, Source: "gone", Message: "m"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DeleteLines(ctx, logstore.Filter{Sources: []string{"gone"}}); err != nil {
		t.Fatal(err)
	}
	if days, _ := e.Days(ctx); len(days) != 1 || !days[0].Equal(logstore.Day(now)) {
		t.Errorf("days with lines: %v", days)
	}
}

// A restart after a delete of the newest lines gives their ids out again. A Tail from before it
// is told to start over, as it would skip the lines with those ids.
func TestTailFromBeforeADeleteAndARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "logs.duckdb")
	now := time.Now()
	e, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Append(ctx, []logstore.LogLine{{Time: now, Source: "kept", Message: "m"}, {Time: now, Source: "gone", Message: "m"}, {Time: now, Source: "gone", Message: "m"}}); err != nil {
		t.Fatal(err)
	}
	p, err := e.Tail(ctx, logstore.Filter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DeleteLines(ctx, logstore.Filter{Sources: []string{"gone"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Tail(ctx, logstore.Filter{}, p.Next); err != nil {
		t.Errorf("before the restart: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if e, err = Open(ctx, path, Options{}); err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err := e.Tail(ctx, logstore.Filter{}, p.Next); !errors.Is(err, logstore.ErrStaleCursor) {
		t.Errorf("after the restart: %v, want ErrStaleCursor", err)
	}
}
