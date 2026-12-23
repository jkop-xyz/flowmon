package duckdb

import (
	"context"
	"math/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// The writer appends a batch again when Append failed, so an Append that failed because its
// context ended must have stored nothing, and must leave no connection behind that the next
// one can't use.
func TestCancelledAppendStoresNothing(t *testing.T) {
	ctx := context.Background()
	e, err := Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	at := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	batch := []logstore.LogLine{{Time: at, Received: at, Message: "one"}, {Time: at, Received: at, Message: "two"}}
	var stored int64
	check := func(round int, what string) {
		t.Helper()
		if n, err := e.CountDay(ctx, at); err != nil {
			t.Fatalf("round %d: counting: %v", round, err)
		} else if n != stored {
			t.Fatalf("round %d: %d lines after %s, want %d", round, n, what, stored)
		}
	}
	// The longest of a few is how far into an Append its context may end.
	var takes time.Duration
	for range 10 {
		start := time.Now()
		if err := e.Append(ctx, batch); err != nil {
			t.Fatal(err)
		}
		takes = max(takes, time.Since(start))
		stored += 2
	}
	failed := 0
	for i := range 1000 {
		cctx, cancel := context.WithCancel(ctx)
		after := time.Duration(rand.Int63n(int64(takes)))
		go func() {
			for start := time.Now(); time.Since(start) < after; {
			}
			cancel()
		}()
		err := e.Append(cctx, batch)
		cancel()
		if err == nil {
			stored += 2
			check(i, "a stored batch")
			continue
		}
		failed++
		check(i, "a cancelled Append")
		if err := e.Append(ctx, batch); err != nil {
			t.Fatalf("round %d: the batch can't be appended again: %v", i, err)
		}
		stored += 2
		check(i, "the batch was appended again")
	}
	if failed == 0 {
		t.Fatal("no Append was cancelled")
	}
}
