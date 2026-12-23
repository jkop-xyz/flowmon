package duckdb

import (
	"context"
	"errors"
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

func TestDeleteLines(t *testing.T) {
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
	n, err := e.DeleteLines(ctx, logstore.Filter{Sources: []string{"flowmon"}, To: now.Add(-7 * 24 * time.Hour)})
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

// A batch that fails on one of its days is stored on none, so it can be appended again.
func TestAppendStoresAllDaysOrNone(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var batch []logstore.LogLine
	for i := range 6 {
		batch = append(batch, logstore.LogLine{Time: time.Date(2026, 12, 1+i, 12, 0, 0, 0, time.UTC), Message: "x"})
	}
	if err := e.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	broken, err := e.ensureDay(ctx, logstore.Day(batch[3].Time))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`ALTER TABLE ` + broken + ` RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := e.Append(ctx, batch); err == nil || errors.Is(err, logstore.ErrInvalidLine) {
			t.Fatalf("err = %v, want one that can be tried again", err)
		}
	}
	if _, err := e.db.Exec(`ALTER TABLE away RENAME TO ` + broken); err != nil {
		t.Fatal(err)
	}
	if err := e.Append(ctx, batch); err != nil {
		t.Fatal(err)
	}
	for _, l := range batch {
		if n, err := e.CountDay(ctx, l.Time); err != nil || n != 2 {
			t.Errorf("%s has %d lines, %v; want 2", l.Time.Format(time.DateOnly), n, err)
		}
	}
}
