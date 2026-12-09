package duckdb

import (
	"context"
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// Moving a store to ClickHouse and back opens the DuckDB file a second time in the same
// process. A query that its context cancelled mid-run must not stop that: see settleConn.
func TestFileOpensAgainAfterInterruptedQueries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "logs.duckdb")
	for i := 0; i < 400; i++ {
		opened := make(chan *Engine, 1)
		go func() {
			e, err := Open(ctx, path, Options{})
			if err != nil {
				t.Error(err)
			}
			opened <- e
		}()
		var e *Engine
		select {
		case e = <-opened:
		case <-time.After(20 * time.Second):
			t.Fatalf("round %d: the file can't be opened again after a query was interrupted", i)
		}
		if e == nil {
			return
		}
		cctx, cancel := context.WithTimeout(ctx, time.Duration(rand.Intn(8000))*time.Microsecond)
		for k := 0; k < 4; k++ {
			if rows, err := e.db.QueryContext(cctx, `SELECT count(*) FROM range(100000) a, range(100) b`); err == nil {
				for rows.Next() {
				}
				rows.Close()
			}
			_, _ = e.db.ExecContext(cctx, `CREATE OR REPLACE TABLE interrupted AS SELECT * FROM range(1000000)`)
		}
		cancel()
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
