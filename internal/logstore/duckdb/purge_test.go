package duckdb

import (
	"context"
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

func (f *failsOnce) PruneSource(ctx context.Context, source string, cutoff time.Time) (int64, error) {
	if !f.failed {
		f.failed = true
		return 0, errors.New("the server went away")
	}
	return f.Engine.PruneSource(ctx, source, cutoff)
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
	if err := purges.Add(ctx, logstore.FlowmonSource, now); err == nil {
		t.Error("Flowmon's own lines can be purged")
	}
	if err := purges.Add(ctx, "gone", now); err != nil {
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
	if purges.Wait(ended, "gone") || left()["gone"] != 3 {
		t.Fatalf("a delete that failed counts as done; left %v", left())
	}

	// Restarted, it goes on.
	if purges, err = logstore.LoadPurges(ctx, state); err != nil {
		t.Fatal(err)
	}
	once(purges)
	if got := left(); !maps.Equal(got, map[string]int64{"kept": 1}) || !purges.Wait(ended, "gone") {
		t.Fatalf("left %v, want only the other Data Source's line", got)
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
	if err := purges.Add(ctx, "gone", time.Now()); err != nil {
		t.Fatal(err)
	}
	if !purges.Wait(ctx, "gone") {
		t.Error("the lines weren't deleted")
	}
	stop()
	<-ended
}
