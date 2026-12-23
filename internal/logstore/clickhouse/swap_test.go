package clickhouse

import (
	"context"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

var swapDay = time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)

// beginSwap imports a day of 10 lines over another 10, and comes back while the server waits
// for a mutation of that day before it swaps the new lines in.
func beginSwap(t *testing.T, e *Engine, direct storeengine.Values) (cancel func(), ended chan error, mutated func() bool) {
	t.Helper()
	ctx := context.Background()
	if err := e.Append(ctx, someLines(swapDay, "old", 10)); err != nil {
		t.Fatal(err)
	}
	mutated = clickhousetest.Busy(t, direct, "log_lines", "app")
	c, cancel := context.WithCancel(ctx)
	ended = make(chan error, 1)
	go func() {
		_, err := e.ImportDay(c, swapDay, func(yield func(logstore.LogLine, error) bool) {
			for _, l := range someLines(swapDay, "new", 10) {
				if !yield(l, nil) {
					return
				}
			}
		})
		ended <- err
	}()
	clickhousetest.AwaitSwap(t, direct)
	return cancel, ended, mutated
}

func wantLines(t *testing.T, e *Engine, mutated func() bool, want int64) {
	t.Helper()
	for !mutated() {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	if n, err := e.CountDay(context.Background(), swapDay); err != nil || n != want {
		t.Errorf("the day holds %d lines, want %d: %v", n, want, err)
	}
}

// Flowmon ended while the server still had a day to replace. The next start doesn't store
// lines that the server would then replace too.
func TestOpenWaitsForTheSwapOfAnEarlierRun(t *testing.T) {
	limit(t, chconn.Cleanup, time.Second)
	fastOwnership(t)
	v := clickhousetest.NewDatabase(t)
	proxy, via := clickhousetest.NewProxy(t, v)
	_, ended, mutated := beginSwap(t, open(t, via), v)
	proxy.Down()
	if err := <-ended; err == nil {
		t.Fatal("the swap got its answer")
	}
	e := open(t, v)
	if err := e.Append(context.Background(), someLines(swapDay, "later", 5)); err != nil {
		t.Fatal(err)
	}
	wantLines(t, e, mutated, 15)
}

// The import ends before the server has replaced the day. Lines written afterwards stay.
func TestAppendsWaitForASwapThatWasGivenUpOn(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	e := open(t, v)
	cancel, ended, mutated := beginSwap(t, e, v)
	cancel()
	if err := <-ended; err == nil {
		t.Fatal("the swap got its answer")
	}
	refused := 0
	for { // as the Queue does
		err := e.Append(context.Background(), someLines(swapDay, "later", 5))
		if err == nil {
			break
		}
		if refused++; refused > 200 {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if refused == 0 {
		t.Error("lines went into a day that is about to be replaced")
	}
	wantLines(t, e, mutated, 15)
}

// A server refuses, by default, to drop a table or partition of over 50 GB. A day that large
// is still replaced and dropped, and lines are not refused for a staging table that can't go.
func TestADayOfAnySizeIsReplacedAndDropped(t *testing.T) {
	ctx := context.Background()
	e := open(t, userWith(t, clickhousetest.NewDatabase(t), "max_table_size_to_drop = 1, max_partition_size_to_drop = 1"))
	for range 2 {
		if _, err := e.ImportDay(ctx, swapDay, func(yield func(logstore.LogLine, error) bool) {
			for _, l := range someLines(swapDay, "new", 10) {
				if !yield(l, nil) {
					return
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	staging := "`" + e.db + "`.log_lines_import_x"
	for _, q := range []string{`CREATE TABLE ` + staging + ` AS ` + e.table(), `INSERT INTO ` + staging + ` SELECT * FROM ` + e.table()} {
		if err := e.write.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	e.unsettled = &unsettledSwap{"ALTER TABLE x", staging}
	if err := e.Append(ctx, someLines(swapDay, "later", 5)); err != nil {
		t.Errorf("lines are refused for a staging table that the server doesn't drop: %v", err)
	}
	if err := e.DropDay(ctx, swapDay); err != nil {
		t.Error(err)
	}
}
