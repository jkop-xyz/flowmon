package clickhouse_test

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// lateWatch is a context whose end the driver's watch over an insert learns late, as when a
// busy host runs that goroutine late.
type lateWatch struct{ context.Context }

func (c lateWatch) Done() <-chan struct{} {
	pc := make([]uintptr, 8)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	for {
		f, more := frames.Next()
		if strings.Contains(f.Function, "contextWatchdog") {
			time.Sleep(50 * time.Millisecond)
		}
		if !more {
			return c.Context.Done()
		}
	}
}

// An insert whose context ends right after it leaves its connection alone: by then the next
// statement can have it. Drivers before 2.51 closed it now and then.
func TestTheEndOfAnInsertsContextLeavesTheNextStatementAlone(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	conn := clickhousetest.Open(t, v)
	ctx := context.Background()
	table := "`" + v[clickhouse.Database] + "`.x"
	if err := conn.Exec(ctx, "CREATE TABLE "+table+" (n UInt64) ENGINE = Null"); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		ictx, cancel := context.WithCancel(ctx)
		b, err := conn.PrepareBatch(lateWatch{ictx}, "INSERT INTO "+table+" (n)")
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Append(uint64(1)); err != nil {
			t.Fatal(err)
		}
		if err := b.Send(); err != nil {
			t.Fatal(err)
		}
		cancel()
		var n uint8
		if err := conn.QueryRow(ctx, "SELECT sleep(0.1)").Scan(&n); err != nil {
			t.Fatalf("the statement after an insert: %v", err)
		}
	}
}
