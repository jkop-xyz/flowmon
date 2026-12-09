package httpserver

import (
	"context"
	"encoding/json"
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
