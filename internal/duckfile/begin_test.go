package duckfile

import (
	"context"
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// A BeginTx whose context ended while it ran must not leave its connection in a transaction:
// the next user of the pool would write into one that nobody commits.
func TestCancelledBeginLeavesNoTransaction(t *testing.T) {
	ctx := context.Background()
	f, err := Open(ctx, filepath.Join(t.TempDir(), "flows.duckdb"), Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.DB().SetMaxOpenConns(1)
	ended := 0
	for i := range 20000 {
		cctx, cancel := context.WithCancel(ctx)
		after := time.Duration(rand.Intn(150)) * time.Microsecond
		go func() {
			for start := time.Now(); time.Since(start) < after; {
			}
			cancel()
		}()
		tx, err := f.DB().BeginTx(cctx, nil)
		if cctx.Err() != nil {
			ended++
		}
		if err == nil {
			_ = tx.Rollback()
		}
		cancel()
		next, err := f.DB().BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("round %d: the connection of a cancelled BeginTx can't begin again: %v", i, err)
		}
		_ = next.Rollback()
	}
	if ended == 0 {
		t.Fatal("no context ended during BeginTx")
	}
}
