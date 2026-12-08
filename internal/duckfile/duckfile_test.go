package duckfile

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

var ctx = context.Background()

func TestOpenRemovesStaleSnapshots(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, snapshotPrefix+"123")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := Open(ctx, filepath.Join(dir, "flows.duckdb"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale snapshot kept: %v", err)
	}
}

func TestMemory(t *testing.T) {
	f, err := Open(ctx, filepath.Join(t.TempDir(), "flows.duckdb"), Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, err := f.Memory(ctx)
	if err != nil || m.Threads != 2 || m.Limit == "" {
		t.Errorf("%+v %v", m, err)
	}
}
