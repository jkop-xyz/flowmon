package clickhouse

import (
	"context"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowdata/flowdatatest"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

var ctx = context.Background()

func open(t testing.TB, v storeengine.Values) *Store {
	t.Helper()
	s, err := Open(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// ClickHouse passes the whole suite every Flow Data engine must pass.
func TestConformance(t *testing.T) {
	flowdatatest.Run(t, func(t *testing.T) flowdata.Store { return open(t, clickhousetest.NewDatabase(t)) })
}
