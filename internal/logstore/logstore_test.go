package logstore_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

func TestSeverityFromOTel(t *testing.T) {
	for n, want := range map[int32]logstore.Severity{
		0: logstore.Info, 1: logstore.Debug, 5: logstore.Debug, 8: logstore.Debug,
		9: logstore.Info, 10: logstore.Info, 11: logstore.Notice, 12: logstore.Notice,
		13: logstore.Warning, 16: logstore.Warning, 17: logstore.Error, 20: logstore.Error,
		21: logstore.Critical, 24: logstore.Critical, 25: logstore.Info, -3: logstore.Info,
	} {
		if got := logstore.SeverityFromOTel(n); got != want {
			t.Errorf("OTel %d = %s, want %s", n, got, want)
		}
	}
}

func TestSeverityFromJournalPriority(t *testing.T) {
	for p := range 8 {
		if got := logstore.SeverityFromJournalPriority(p); int(got) != p {
			t.Errorf("PRIORITY %d = %d", p, got)
		}
	}
	for _, p := range []int{-1, 8, 99} {
		if got := logstore.SeverityFromJournalPriority(p); got != logstore.Info {
			t.Errorf("PRIORITY %d = %s, want info", p, got)
		}
	}
}

func TestSeverityOrder(t *testing.T) {
	if !logstore.Emergency.Valid() || !logstore.Debug.Valid() || logstore.Severity(8).Valid() {
		t.Error("valid severities are 0 to 7")
	}
	if logstore.Error.String() != "error" || logstore.Severity(9).String() != "unknown" {
		t.Error("names")
	}
}

// slowEngine blocks Append until released, and records what it stored.
type slowEngine struct {
	logstore.Engine
	release chan struct{}
	err     error

	mu      sync.Mutex
	stored  []logstore.LogLine
	batches []int
}

func (e *slowEngine) Append(_ context.Context, b []logstore.LogLine) error {
	<-e.release
	if e.err != nil {
		return e.err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stored = append(e.stored, b...)
	e.batches = append(e.batches, len(b))
	return nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func lines(n int) []logstore.LogLine {
	out := make([]logstore.LogLine, n)
	for i := range out {
		out[i] = logstore.LogLine{Message: "x"}
	}
	return out
}

func TestQueueRefusesWhenFullWithoutBlocking(t *testing.T) {
	eng := &slowEngine{release: make(chan struct{})}
	q := logstore.NewQueue(eng, logstore.QueueOptions{Capacity: 100, BatchLines: 10, RetryAfter: 3 * time.Second, Logger: quiet()})
	if err := q.Append("a", lines(60)); err != nil {
		t.Fatal(err)
	}
	if err := q.Append("b", lines(40)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := q.Append("b", lines(1))
	if took := time.Since(start); took > 50*time.Millisecond {
		t.Errorf("a full queue took %s to refuse", took)
	}
	var full *logstore.FullError
	if !errors.Is(err, logstore.ErrFull) || !errors.As(err, &full) || full.RetryAfter != 3*time.Second {
		t.Fatalf("err = %v, want a *FullError with RetryAfter 3s", err)
	}
	if err := q.Append("a", lines(101)); !errors.Is(err, logstore.ErrTooLarge) {
		t.Errorf("over capacity: %v", err)
	}
	if got := q.Stats(); got.Queued != 100 || got.Capacity != 100 {
		t.Errorf("stats = %+v", got)
	}
	want := map[string]logstore.SourceCounts{"a": {Accepted: 60, Refused: 101}, "b": {Accepted: 40, Refused: 1}}
	for k, v := range want {
		if got := q.Counts()[k]; got != v {
			t.Errorf("counts[%s] = %+v, want %+v", k, got, v)
		}
	}
	close(eng.release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.Append("b", lines(1)); err != nil {
		t.Errorf("after draining: %v", err)
	}
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if len(eng.stored) != 101 {
		t.Errorf("%d lines stored, want the 100 accepted and 1 more", len(eng.stored))
	}
	for _, n := range eng.batches {
		if n > 60 { // whole batches, up to about BatchLines, but never split
			t.Errorf("a write of %d lines", n)
		}
	}
}

func TestQueueWritesInBatchesWithOneWriter(t *testing.T) {
	eng := &slowEngine{release: make(chan struct{})}
	q := logstore.NewQueue(eng, logstore.QueueOptions{Capacity: 1000, BatchLines: 50, Logger: quiet()})
	for range 20 {
		if err := q.Append("a", lines(10)); err != nil {
			t.Fatal(err)
		}
	}
	close(eng.release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if len(eng.stored) != 200 {
		t.Fatalf("%d lines stored, want 200", len(eng.stored))
	}
	if len(eng.batches) >= 20 || slices.Max(eng.batches) > 50 {
		t.Errorf("batches %v: want fewer writes than appends, none over 50", eng.batches)
	}
	if err := q.Append("a", lines(1)); !errors.Is(err, logstore.ErrClosed) {
		t.Errorf("after Close: %v", err)
	}
}

func TestQueueFillsInWhatTheSenderLeftOut(t *testing.T) {
	eng := &slowEngine{release: make(chan struct{})}
	close(eng.release)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := logstore.NewQueue(eng, logstore.QueueOptions{Now: func() time.Time { return now }, Logger: quiet()})
	sent := now.Add(-time.Hour)
	err := q.Append("ds-1", []logstore.LogLine{
		{Time: sent, Source: "forged", Received: now.Add(-time.Hour)},
		{},
		{Time: now.Add(48 * time.Hour)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Append("ds-1", []logstore.LogLine{{Severity: 9}}); !errors.Is(err, logstore.ErrInvalidLine) {
		t.Errorf("bad severity: %v", err)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, wantTime := range []time.Time{sent, now, now} {
		l := eng.stored[i]
		if l.Source != "ds-1" || !l.Received.Equal(now) || !l.Time.Equal(wantTime) {
			t.Errorf("line %d = %+v", i, l)
		}
	}
	if c := q.Counts()["ds-1"]; c.Accepted != 3 || c.Refused != 0 {
		t.Errorf("counts = %+v", c)
	}
}

func TestQueueCountsLinesThatCannotBeStored(t *testing.T) {
	eng := &slowEngine{release: make(chan struct{}), err: fmt.Errorf("%w: no", logstore.ErrInvalidLine)}
	close(eng.release)
	q := logstore.NewQueue(eng, logstore.QueueOptions{Capacity: 10, Logger: quiet()})
	if err := q.Append("a", lines(4)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if c := q.Counts()["a"]; c.Accepted != 4 || c.Failed != 4 {
		t.Errorf("counts = %+v", c)
	}
	if q.Stats().Queued != 0 {
		t.Error("failed lines still hold room")
	}
}

// The lines of a deleted Data Source can still wait when its counts go.
func TestQueueForgetsADataSource(t *testing.T) {
	eng := &slowEngine{release: make(chan struct{}), err: fmt.Errorf("%w: no", logstore.ErrInvalidLine)}
	q := logstore.NewQueue(eng, logstore.QueueOptions{Capacity: 10, Logger: quiet()})
	for _, source := range []string{"gone", "kept"} {
		if err := q.Append(source, lines(2)); err != nil {
			t.Fatal(err)
		}
	}
	q.Forget("gone")
	close(eng.release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if c := q.Counts(); len(c) != 1 || c["kept"].Failed != 2 {
		t.Errorf("counts = %+v, want only those of kept", c)
	}
	if q.Stats().Queued != 0 {
		t.Error("lines of a forgotten source still hold room")
	}
}

// daysEngine keeps day sizes in memory, for the Keeper.
type daysEngine struct {
	logstore.Engine
	days map[time.Time]int64
}

func (e *daysEngine) Days(context.Context) ([]time.Time, error) {
	var out []time.Time
	for d := range e.days {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return out, nil
}
func (e *daysEngine) DropDay(_ context.Context, d time.Time) error { delete(e.days, d); return nil }
func (e *daysEngine) Disk(context.Context) (logstore.Disk, error) {
	var n int64
	for _, v := range e.days {
		n += v
	}
	return logstore.Disk{Used: n, File: n}, nil
}

func TestKeeperRetentionAndBudgetDropWholeDays(t *testing.T) {
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	day := func(ago int) time.Time { return logstore.Day(now).AddDate(0, 0, -ago) }
	eng := &daysEngine{days: map[time.Time]int64{day(40): 100, day(31): 100, day(30): 100, day(5): 100, day(1): 100, day(0): 100}}
	k := &logstore.Keeper{Engine: eng, RetentionDays: func() int { return 30 }, Now: func() time.Time { return now }, Logger: quiet()}
	if err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 30 days of 24 hours back from 15:00 keeps the day that began 30 days before today's midnight.
	got, _ := eng.Days(context.Background())
	if want := []time.Time{day(30), day(5), day(1), day(0)}; !slices.Equal(got, want) {
		t.Errorf("after retention: %v, want %v", got, want)
	}
	if s := k.Status(); len(s.Dropped) != 0 || s.Over {
		t.Errorf("no budget, but status = %+v", s)
	}

	k.MaxBytes = 250
	if err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ = eng.Days(context.Background())
	if want := []time.Time{day(1), day(0)}; !slices.Equal(got, want) {
		t.Errorf("after budget: %v, want %v", got, want)
	}
	s := k.Status()
	if want := []time.Time{day(30), day(5)}; !slices.Equal(s.Dropped, want) || s.Over || s.MaxBytes != 250 {
		t.Errorf("status = %+v", s)
	}

	// Today is never dropped, so a budget below one day is reported as over.
	k.MaxBytes = 50
	if err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ = eng.Days(context.Background())
	if want := []time.Time{day(0)}; !slices.Equal(got, want) || !k.Status().Over {
		t.Errorf("under a tiny budget: %v, status %+v", got, k.Status())
	}
}

func TestQueueFilesOldLinesAtTheirReceivedTime(t *testing.T) {
	eng := &slowEngine{release: make(chan struct{})}
	close(eng.release)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	q := logstore.NewQueue(eng, logstore.QueueOptions{Now: func() time.Time { return now }, RetentionDays: func(string) int { return 30 }, Logger: quiet()})
	epoch := time.Unix(0, 1).UTC()
	lastKept := time.Date(2026, 11, 8, 23, 0, 0, 0, time.UTC) // its day ends after now minus 30 days
	firstDropped := time.Date(2026, 11, 7, 23, 0, 0, 0, time.UTC)
	future := now.Add(48 * time.Hour)
	own := map[string]string{"a": "b"}
	if err := q.Append("ds-1", []logstore.LogLine{
		{Time: epoch, Fields: own}, {Time: firstDropped}, {Time: lastKept}, {Time: now.Add(-time.Hour)}, {Time: future}, {},
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	type want struct {
		time   time.Time
		sender string
	}
	for i, w := range []want{
		{now, "1970-01-01T00:00:00.000000001Z"}, {now, "2026-11-07T23:00:00Z"}, {lastKept, ""}, {now.Add(-time.Hour), ""},
		{now, future.Format(time.RFC3339Nano)}, {now, ""},
	} {
		l := eng.stored[i]
		if !l.Time.Equal(w.time) || l.Fields[logstore.SenderTimeField] != w.sender {
			t.Errorf("line %d: time %v, fields %v; want %v, sender_time %q", i, l.Time, l.Fields, w.time, w.sender)
		}
	}
	if own["sender_time"] != "" || len(own) != 1 {
		t.Errorf("the sender's own map was changed: %v", own)
	}
	if eng.stored[0].Fields["a"] != "b" {
		t.Errorf("the line's own fields are kept: %v", eng.stored[0].Fields)
	}
}

func TestQueueWithoutRetentionKeepsOldTimes(t *testing.T) {
	eng := &slowEngine{release: make(chan struct{})}
	close(eng.release)
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: quiet()})
	old := time.Unix(0, 1).UTC()
	_ = q.Append("ds-1", []logstore.LogLine{{Time: old}})
	_ = q.Close(context.Background())
	if !eng.stored[0].Time.Equal(old) || eng.stored[0].Fields != nil {
		t.Errorf("line = %+v", eng.stored[0])
	}
}
