package duckdb

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// With a disk budget, the Keeper drops the oldest whole days and the file stops growing:
// a dropped day's space is reused by the days after it.
func TestBudgetStopsTheFileGrowing(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var now time.Time
	k := &logstore.Keeper{Engine: e, RetentionDays: func() int { return 365 }, Now: func() time.Time { return now },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}

	// Size of one day of logs, to set a budget of about three of them.
	writeDay := func(day int) {
		var batch []logstore.LogLine
		for i := range 20_000 {
			batch = append(batch, logstore.LogLine{Time: start.AddDate(0, 0, day).Add(time.Duration(i) * time.Second),
				Source: "ds", Host: "h", Message: fmt.Sprintf("line %d of day %d with some text to take space, %d", i, day, i*7919)})
		}
		if err := e.Append(ctx, batch); err != nil {
			t.Fatal(err)
		}
		now = start.AddDate(0, 0, day).Add(23 * time.Hour)
	}
	writeDay(0)
	if _, err := e.db.ExecContext(ctx, `CHECKPOINT`); err != nil {
		t.Fatal(err)
	}
	one, err := e.Disk(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k.MaxBytes = one.Used * 3

	var files []int64
	for day := 1; day <= 14; day++ {
		writeDay(day)
		if err := k.Once(ctx); err != nil {
			t.Fatal(err)
		}
		d, _ := e.Disk(ctx)
		days, _ := e.Days(ctx)
		// Either under the budget, or only today is left.
		if d.Used > k.MaxBytes && len(days) > 1 {
			t.Fatalf("day %d: %d bytes used of a %d budget with %d days kept", day, d.Used, k.MaxBytes, len(days))
		}
		if len(days) > 4 {
			t.Fatalf("day %d: %d days kept under a budget of about three", day, len(days))
		}
		files = append(files, d.File)
	}
	// The file plateaus: the last days' size is no more than what the middle days reached,
	// plus the slack of one more day written before the next check.
	if last, mid := files[len(files)-1], files[6]; last > mid+mid/3 {
		t.Errorf("file kept growing: %v", files)
	}
	if k.Status().LastDrop.IsZero() {
		t.Error("the budget never dropped a day")
	}
}

// pruneFails is an engine whose per-source pruning always fails.
type pruneFails struct{ *Engine }

func (pruneFails) DeleteLines(context.Context, logstore.Filter) (int64, error) {
	return 0, fmt.Errorf("pruning broke")
}

// A failed DeleteLines is logged and the disk budget still runs.
func TestFailedSourcePruneDoesNotSkipTheBudget(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	old := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := old.AddDate(0, 0, 3)
	if err := e.Append(ctx, []logstore.LogLine{{Time: old, Source: "ds", Message: "old day"}, {Time: now, Source: "ds", Message: "today"}}); err != nil {
		t.Fatal(err)
	}
	k := &logstore.Keeper{Engine: pruneFails{e}, RetentionDays: func() int { return 365 }, MaxBytes: 1, Now: func() time.Time { return now },
		SourceRetention: func() map[string]time.Duration { return map[string]time.Duration{"flowmon": time.Hour} },
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := k.Once(ctx); err != nil {
		t.Fatalf("Once = %v, want the prune failure only logged", err)
	}
	if days, _ := e.Days(ctx); len(days) != 1 {
		t.Errorf("%d days left, want the budget to have dropped the old one", len(days))
	}
}

// A Data Source's own retention may be shorter or longer than the general one. A day goes
// once nobody keeps its lines.
func TestEachDataSourceHasItsOwnRetention(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	var lines []logstore.LogLine
	for ago := range 60 {
		for _, source := range []string{"short", "long", "usual", "gone"} {
			lines = append(lines, logstore.LogLine{Time: now.AddDate(0, 0, -ago), Source: source, Message: "m"})
		}
	}
	if err := e.Append(ctx, lines); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	own := map[string]time.Duration{"short": 3 * day, "long": 40 * day}
	k := &logstore.Keeper{Engine: e, RetentionDays: func() int { return 10 }, Now: func() time.Time { return now },
		SourceRetention: func() map[string]time.Duration { return own }, Logger: slog.New(slog.DiscardHandler)}
	left := func() map[string]int64 {
		t.Helper()
		if err := k.Once(ctx); err != nil {
			t.Fatal(err)
		}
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
	// Today, and the days any part of which is within the retention.
	if got, want := left(), (map[string]int64{"short": 4, "long": 41, "usual": 11, "gone": 11}); !maps.Equal(got, want) {
		t.Errorf("lines left %v, want %v", got, want)
	}
	own = map[string]time.Duration{"short": 3 * day}
	if got, want := left(), (map[string]int64{"short": 4, "long": 11, "usual": 11, "gone": 11}); !maps.Equal(got, want) {
		t.Errorf("without a longer one: lines left %v, want %v", got, want)
	}
	if days, _ := e.Days(ctx); len(days) != 11 {
		t.Errorf("%d days left, want 11", len(days))
	}
}
