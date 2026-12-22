package clickhouse

import (
	"context"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// What a store move and retention ask of a day may say nothing for longer than ReadTimeout.
func TestLongStatementsOutliveTheReadTimeout(t *testing.T) {
	old := chconn.ReadTimeout
	chconn.ReadTimeout = time.Second
	t.Cleanup(func() { chconn.ReadTimeout = old })
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	e := open(t, v)
	ctx := context.Background()
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	line := logstore.LogLine{Time: day.Add(time.Hour), Received: day.Add(time.Hour), Source: "ds", Message: "hello"}
	if err := e.Append(ctx, []logstore.LogLine{line}); err != nil {
		t.Fatal(err)
	}
	lines := func(yield func(logstore.LogLine, error) bool) { yield(line, nil) }
	for _, c := range []struct {
		name, statement string
		call            func() error
	}{
		{"export of a day", "ORDER BY time, id", func() error {
			for _, err := range e.ExportDay(ctx, day) {
				if err != nil {
					return err
				}
			}
			return nil
		}},
		{"count of a day", "SELECT count()", func() error { _, err := e.CountDay(ctx, day); return err }},
		{"replaced day", "REPLACE PARTITION", func() error { _, err := e.ImportDay(ctx, day, lines); return err }},
		{"deletion of a Source's lines", "DELETE FROM", func() error { _, err := e.PruneSource(ctx, "ds", day.Add(24*time.Hour)); return err }},
		{"drop", "DROP PARTITION", func() error { return e.DropDay(ctx, day) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			proxy.Slow(c.statement, 1200*time.Millisecond)
			defer proxy.Slow("", 0)
			began := time.Now()
			if err := c.call(); err != nil {
				t.Error(err)
			}
			if time.Since(began) < 1200*time.Millisecond {
				t.Errorf("no statement with %q was slow", c.statement)
			}
		})
	}
}
