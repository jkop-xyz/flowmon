package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
)

func TestLogStoreCardAndStatus(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "logs.duckdb")
	eng, err := logduckdb.Open(ctx, path, logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	q := logstore.NewQueue(eng, logstore.QueueOptions{Capacity: 5, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer q.Close(ctx)
	if err := q.Append("ds-otlp", []logstore.LogLine{{Time: now, Message: "a"}, {Time: now.Add(-48 * time.Hour), Message: "b"}}); err != nil {
		t.Fatal(err)
	}
	if err := q.Append("ds-otlp", make([]logstore.LogLine, 9)); err == nil {
		t.Fatal("a batch over the capacity was accepted")
	}
	if err := q.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	keeper := &logstore.Keeper{Engine: eng, MaxBytes: 1 << 30, RetentionDays: func() int { return 30 }, Now: func() time.Time { return now }}
	if err := keeper.Once(ctx); err != nil {
		t.Fatal(err)
	}
	h := New(Options{UI: builtUI, Now: func() time.Time { return now },
		FlowStore: &FlowStoreOptions{Store: fakeDisk{}, Cap: fakeDisk{}, Engine: "duckdb"},
		LogStore:  &LogStoreOptions{Engine: eng, Keeper: keeper, Queue: q, Path: path, RetentionDays: func() int { return 30 }}})

	rec := get(t, h, "/api/log-store")
	var info logStoreJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s %v", rec.Code, rec.Body.String(), err)
	}
	if info.Engine != "duckdb" || info.Path != path || info.UsedBytes == 0 || info.MaxBytes != 1<<30 || info.RetentionDays != 30 ||
		info.Days != 2 || info.OldestDay == nil || info.Budget == nil || info.Budget.Over || info.Queue.Capacity != 5 ||
		len(info.Sources) != 1 || info.Sources[0] != (logSourceJSON{"ds-otlp", 2, 9, 0}) {
		t.Errorf("%s", rec.Body.String())
	}

	// The footer reads both engines from /api/status.
	rec = get(t, h, "/api/status")
	for _, want := range []string{`"flowStore":{"engine":"duckdb"`, `"logStore":{"engine":"duckdb"`, `"overBudget":false`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("status lacks %s: %s", want, rec.Body.String())
		}
	}

	rec = get(t, New(Options{UI: builtUI, Metrics: &MetricsOptions{}, LogStore: &LogStoreOptions{Engine: eng, Keeper: keeper, Queue: q, RetentionDays: func() int { return 30 }}}), "/metrics")
	for _, want := range []string{`flowmon_logstore_lines_accepted_total{source="ds-otlp"} 2`, `flowmon_logstore_lines_refused_total{source="ds-otlp"} 9`,
		`flowmon_logstore_queue_capacity 5`, `flowmon_logstore_max_bytes 1073741824`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("metrics lack %s", want)
		}
	}
}

func TestStatusWithoutALogStore(t *testing.T) {
	rec := get(t, New(Options{UI: builtUI}), "/api/status")
	if strings.Contains(rec.Body.String(), "logStore") {
		t.Errorf("status %s", rec.Body.String())
	}
}

type fakeSizes func(ctx context.Context) (map[string]logstore.SourceUse, error)

func (f fakeSizes) BySource(ctx context.Context) (map[string]logstore.SourceUse, error) {
	return f(ctx)
}

func TestLogStoreSizes(t *testing.T) {
	for _, c := range []struct {
		sizes  fakeSizes
		status int
		want   string
	}{
		{func(context.Context) (map[string]logstore.SourceUse, error) {
			return map[string]logstore.SourceUse{"b": {Lines: 1, Bytes: 10}, "a": {Lines: 2, Bytes: 20}}, nil
		}, http.StatusOK, `{"complete":true,"sources":[{"source":"a","lines":2,"bytes":20},{"source":"b","lines":1,"bytes":10}]}`},
		{func(context.Context) (map[string]logstore.SourceUse, error) { return nil, logstore.ErrUnavailable }, http.StatusServiceUnavailable, `{"error":"the log store can't be read"}`},
	} {
		rec := get(t, New(Options{UI: builtUI, LogStore: &LogStoreOptions{Engine: logstore.Unavailable(context.DeadlineExceeded), Sizes: c.sizes}}), "/api/log-store/sizes")
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != c.status || got != c.want {
			t.Errorf("%d %s, want %d %s", rec.Code, got, c.status, c.want)
		}
	}
}

// A Log Store that couldn't be opened still has a card that says why, and the metrics
// never show Flowmon's own source (/metrics has no user, so no system:logs).
func TestLogStoreCardOnAnUnavailableStoreAndMetricsWithoutFlowmonSource(t *testing.T) {
	eng := logstore.Unavailable(context.DeadlineExceeded)
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer q.Close(context.Background())
	_ = q.Append("ds-otlp", []logstore.LogLine{{Time: time.Now(), Message: "a"}})
	_ = q.Append(logstore.FlowmonSource, []logstore.LogLine{{Time: time.Now(), Message: "own"}})
	lo := &LogStoreOptions{Engine: eng, Keeper: &logstore.Keeper{Engine: eng}, Queue: q, RetentionDays: func() int { return 30 }}
	rec := get(t, New(Options{UI: builtUI, LogStore: lo}), "/api/log-store")
	var info logStoreJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || rec.Code != http.StatusOK || info.Unavailable == "" || len(info.Sources) == 0 || info.Sources[0].Refused != 1 {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
	rec = get(t, New(Options{UI: builtUI, Metrics: &MetricsOptions{}, LogStore: lo}), "/metrics")
	if body := rec.Body.String(); !strings.Contains(body, `flowmon_logstore_lines_refused_total{source="ds-otlp"} 1`) || strings.Contains(body, `source="flowmon"`) {
		t.Errorf("metrics: %s", body)
	}
}

// awayLogs is a Log Store that can be read but takes no lines, such as one on a full disk.
type awayLogs struct{ logstore.Engine }

func (awayLogs) Append(context.Context, []logstore.LogLine) error {
	return fmt.Errorf("%w: not enough space", logstore.ErrNoAnswer)
}

func TestLogStoreThatTakesNoLinesIsNotReportedAsFine(t *testing.T) {
	ctx := context.Background()
	duck, err := logduckdb.Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer duck.Close()
	eng := awayLogs{duck}
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer func() {
		cctx, cancel := context.WithTimeout(ctx, time.Millisecond)
		defer cancel()
		_ = q.Close(cctx)
	}()
	h := New(Options{UI: builtUI, LogStore: &LogStoreOptions{Engine: eng, Keeper: &logstore.Keeper{Engine: eng}, Queue: q, RetentionDays: func() int { return 30 }}})
	if body := get(t, h, "/api/status").Body.String(); strings.Contains(body, "retrying") {
		t.Errorf("status before any line: %s", body)
	}
	if err := q.Append("ds-otlp", []logstore.LogLine{{Time: time.Now(), Message: "a"}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); q.Stats().Retrying == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the queue never noticed")
		}
	}
	if body := get(t, h, "/api/status").Body.String(); !strings.Contains(body, `"retrying":true`) {
		t.Errorf("status: %s", body)
	}
	var info logStoreJSON
	if err := json.Unmarshal(get(t, h, "/api/log-store").Body.Bytes(), &info); err != nil || info.Queue.Queued != 1 || !strings.Contains(info.Queue.Retrying, "not enough space") {
		t.Errorf("card: %+v, %v", info.Queue, err)
	}
}

// hangingDisk is a Log Store on a server that hangs.
type hangingDisk struct{ logstore.Engine }

func (hangingDisk) Name() string { return "clickhouse" }
func (hangingDisk) Disk(context.Context) (logstore.Disk, error) {
	time.Sleep(6 * time.Second) // as connecting does, whatever the context says
	return logstore.Disk{}, context.DeadlineExceeded
}
func (hangingDisk) Append(ctx context.Context, _ []logstore.LogLine) error {
	<-ctx.Done()
	return fmt.Errorf("%w: %w", logstore.ErrNoAnswer, ctx.Err())
}

// While the Log Store's server hangs, /api/status answers soon and says so.
func TestStatusWhileTheLogStoreHangs(t *testing.T) {
	q := logstore.NewQueue(hangingDisk{}, logstore.QueueOptions{Logger: slog.New(slog.DiscardHandler)})
	defer func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = q.Close(ctx)
	}()
	if err := q.Append("ds", []logstore.LogLine{{Message: "x"}}); err != nil {
		t.Fatal(err)
	}
	h := New(Options{UI: builtUI, LogStore: &LogStoreOptions{Engine: hangingDisk{}, Keeper: &logstore.Keeper{}, Queue: q, RetentionDays: func() int { return 30 }}})
	for start := time.Now(); ; {
		asked := time.Now()
		rec := get(t, h, "/api/status")
		if took := time.Since(asked); took > 4*time.Second {
			t.Fatalf("/api/status took %s", took)
		}
		if strings.Contains(rec.Body.String(), `"retrying":true`) {
			return
		}
		if time.Since(start) > 15*time.Second {
			t.Fatal("the banner never came")
		}
	}
}
