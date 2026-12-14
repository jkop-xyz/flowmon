package duckdb

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/logstore/logstoretest"
)

func TestConformance(t *testing.T) {
	logstoretest.Run(t, func(t *testing.T) logstore.Engine {
		e, err := Open(context.Background(), filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	})
}

func TestPruneSource(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	line := func(src string, age time.Duration, msg string) logstore.LogLine {
		return logstore.LogLine{Time: now.Add(-age), Received: now, Source: src, Severity: logstore.Info, Message: msg}
	}
	if err := e.Append(ctx, []logstore.LogLine{
		line("flowmon", 10*24*time.Hour, "flowmon old"), line("flowmon", time.Hour, "flowmon new"),
		line("flowmon", 7*24*time.Hour+time.Hour, "flowmon same day as cutoff"),
		line("other", 10*24*time.Hour, "other old"),
	}); err != nil {
		t.Fatal(err)
	}
	n, err := e.PruneSource(ctx, "flowmon", now.Add(-7*24*time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("pruned %d, %v; want 2", n, err)
	}
	page, err := e.Search(ctx, logstore.Filter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range page.Lines {
		got = append(got, l.Message)
	}
	if len(got) != 2 || got[0] != "flowmon new" || got[1] != "other old" {
		t.Errorf("left %v, want the new Flowmon line and the other source's old one", got)
	}
}
