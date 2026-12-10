package duckfile

import (
	"context"
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// Moving Flow Data to ClickHouse and back, or a restart in a test, opens the Flow Store's
// file a second time in the same process. A query that its context cancelled mid-run must
// not stop that: see Settle.
func TestFileOpensAgainAfterInterruptedQueries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	for i := 0; i < 200; i++ {
		opened := make(chan *File, 1)
		go func() {
			f, err := Open(ctx, path, Options{})
			if err != nil {
				t.Error(err)
			}
			opened <- f
		}()
		var f *File
		select {
		case f = <-opened:
		case <-time.After(20 * time.Second):
			t.Fatalf("round %d: the file can't be opened again after a query was interrupted", i)
		}
		if f == nil {
			return
		}
		cctx, cancel := context.WithTimeout(ctx, time.Duration(rand.Intn(8000))*time.Microsecond)
		for k := 0; k < 4; k++ {
			if rows, err := f.DB().QueryContext(cctx, `SELECT count(*) FROM range(100000) a, range(100) b`); err == nil {
				for rows.Next() {
				}
				rows.Close()
			}
			_, _ = f.DB().ExecContext(cctx, `CREATE OR REPLACE TABLE interrupted AS SELECT * FROM range(1000000)`)
		}
		cancel()
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
