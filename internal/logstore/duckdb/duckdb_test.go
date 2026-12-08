package duckdb

import (
	"context"
	"path/filepath"
	"testing"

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
