package duckdb

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

func TestOpenRefusesANewerSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "logs.duckdb")
	e, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := e.SchemaVersion(ctx); v != len(migrations) {
		t.Errorf("schema version %d, want %d", v, len(migrations))
	}
	if _, err := e.db.ExecContext(ctx, `INSERT INTO logstore_migrations VALUES (?, now())`, len(migrations)+1); err != nil {
		t.Fatal(err)
	}
	e.Close()
	if _, err := Open(ctx, path, Options{}); err == nil || !strings.Contains(err.Error(), "newer than this Flowmon") {
		t.Errorf("opening a newer schema: %v", err)
	}
}

// A reopened store keeps its lines and goes on numbering after the newest, so Tail
// cursors from before a restart stay valid.
func TestReopenKeepsLinesAndIds(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "logs.duckdb")
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	e, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Append(ctx, []logstore.LogLine{{Time: at, Message: "one"}, {Time: at.Add(-48 * time.Hour), Message: "two"}}); err != nil {
		t.Fatal(err)
	}
	tp, _ := e.Tail(ctx, logstore.Filter{}, "")
	e.Close()

	e, err = Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Append(ctx, []logstore.LogLine{{Time: at, Message: "three"}}); err != nil {
		t.Fatal(err)
	}
	after, err := e.Tail(ctx, logstore.Filter{}, tp.Next)
	if err != nil || len(after.Lines) != 1 || after.Lines[0].Message != "three" {
		t.Errorf("Tail after a restart: %v, %v", after.Lines, err)
	}
	if days, _ := e.Days(ctx); len(days) != 2 {
		t.Errorf("days = %v", days)
	}
}
