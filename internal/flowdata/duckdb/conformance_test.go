package duckdb

import (
	"path/filepath"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowdata/flowdatatest"
)

// The DuckDB engine passes the suite every Flow Data engine must pass.
func TestConformance(t *testing.T) {
	flowdatatest.Run(t, func(t *testing.T) flowdata.Store {
		f, err := duckfile.Open(ctx, filepath.Join(t.TempDir(), "flows.duckdb"), duckfile.Options{MemoryLimit: "256MB", Threads: 2})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		s, err := New(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}
