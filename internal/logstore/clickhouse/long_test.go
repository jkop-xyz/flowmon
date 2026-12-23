package clickhouse

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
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
		{"deletion of a Source's lines", "DELETE FROM", func() error { _, err := e.DeleteLines(ctx, linesBefore("ds", day.Add(24*time.Hour))); return err }},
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

func limit(t *testing.T, k chconn.Kind, d time.Duration) {
	old := chconn.Limits[k]
	chconn.Limits[k] = d
	t.Cleanup(func() { chconn.Limits[k] = old })
}

func someLines(day time.Time, source string, n int) []logstore.LogLine {
	var out []logstore.LogLine
	for i := range n {
		at := day.Add(time.Duration(i) * time.Second)
		out = append(out, logstore.LogLine{Time: at, Received: at, Source: source, Message: "hello"})
	}
	return out
}

// A server that keeps a Source's delete waiting, as with a full disk, holds up neither
// retention nor the disk budget, and gets no second delete for the same lines.
func TestADeleteThatWaitsDoesNotStopTheKeeper(t *testing.T) {
	limit(t, chconn.Prune, 500*time.Millisecond)
	e := open(t, clickhousetest.NewDatabase(t))
	ctx := context.Background()
	today := logstore.Day(time.Now())
	var days []time.Time
	for i := range 4 {
		days = append(days, today.AddDate(0, 0, i-4))
		if err := e.Append(ctx, append(someLines(days[i], "ds", 5), someLines(days[i], "other", 5)...)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.write.Exec(ctx, `SYSTEM STOP MERGES `+e.table()); err != nil {
		t.Fatal(err)
	}
	disk, err := e.Disk(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// "ds" keeps nothing before today.
	k := &logstore.Keeper{Engine: e, RetentionDays: func() int { return 30 }, MaxBytes: disk.Used - 1, Logger: quiet(),
		SourceRetention: func() map[string]time.Duration { return map[string]time.Duration{"ds": time.Nanosecond} }}
	for run := range 5 {
		began := time.Now()
		if err := k.Once(ctx); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(began); took > 5*time.Second {
			t.Fatalf("run %d took %s", run, took)
		}
	}
	if left, err := e.Days(ctx); err != nil || len(left) != 3 || !left[0].Equal(days[1]) {
		t.Errorf("days left: %v, %v: the budget didn't drop the oldest", left, err)
	}
	queued, err := e.unfinished(ctx)
	if err != nil || len(queued) == 0 || len(queued) > 4 {
		t.Errorf("%d deletes wait on the server, want one a day: %v", len(queued), err)
	}
	if _, err := e.DeleteLines(ctx, linesBefore("ds", today)); !errors.Is(err, logstore.ErrDeleteQueued) {
		t.Errorf("DeleteLines while deletes wait: %v", err)
	}
	if err := e.write.Exec(ctx, `SYSTEM START MERGES `+e.table()); err != nil {
		t.Fatal(err)
	}
	limit(t, chconn.Prune, time.Minute)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, err := e.DeleteLines(ctx, linesBefore("ds", today)); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	for _, d := range days[1:] {
		if n, err := e.CountDay(ctx, d); err != nil || n != 5 {
			t.Errorf("%s holds %d lines, want those of the other Source: %v", d.Format("2006-01-02"), n, err)
		}
	}
}

// Cancelling an import into a server that went silent doesn't wait for its staging table.
func TestACancelledImportDoesNotWaitForItsStagingTable(t *testing.T) {
	limit(t, chconn.Cleanup, time.Second)
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	e := open(t, v)
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(context.Background())
	var cancelled time.Time
	_, err := e.ImportDay(ctx, day, func(yield func(logstore.LogLine, error) bool) {
		if !yield(someLines(day, "ds", 1)[0], nil) {
			return
		}
		proxy.Silence()
		cancelled = time.Now()
		cancel()
		yield(logstore.LogLine{}, ctx.Err())
	})
	if took := time.Since(cancelled); err == nil || took > 5*time.Second {
		t.Errorf("ImportDay came back %s after the cancel: %v", took, err)
	}
	proxy.Down()
}

// userWith is a user of v with these settings in its profile, and all rights.
func userWith(t *testing.T, v storeengine.Values, settings string) storeengine.Values {
	t.Helper()
	u := clickhousetest.NewUser(t, v, "test")
	conn := clickhousetest.Open(t, v)
	for _, q := range []string{
		`ALTER USER ` + u[chconn.User] + ` SETTINGS ` + settings,
		`GRANT CURRENT GRANTS ON *.* TO ` + u[chconn.User],
	} {
		if err := conn.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

// A profile may cap max_execution_time below what Flowmon gives a long statement.
func TestAProfileMayCapTheExecutionTime(t *testing.T) {
	ctx := context.Background()
	e := open(t, userWith(t, clickhousetest.NewDatabase(t), "max_execution_time = 600 MIN 0 MAX 3600"))
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	if err := e.Append(ctx, someLines(day, "ds", 3)); err != nil {
		t.Fatal(err)
	}
	if n, err := e.ImportDay(ctx, day, e.ExportDay(ctx, day)); err != nil || n != 3 {
		t.Errorf("import of an export: %d lines, %v", n, err)
	}
	if n, err := e.DeleteLines(ctx, linesBefore("ds", day.Add(24*time.Hour))); err != nil || n != 3 {
		t.Errorf("deleting a Source's lines: %d, %v", n, err)
	}
	if err := e.DropDay(ctx, day); err != nil {
		t.Error(err)
	}
}

// Another Flowmon that takes the database over during a long import keeps its day.
func TestADayIsNotSwappedAfterTheDatabaseIsLost(t *testing.T) {
	fastOwnership(t)
	e := open(t, clickhousetest.NewDatabase(t))
	ctx := context.Background()
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	if err := e.Append(ctx, someLines(day, "ds", 3)); err != nil {
		t.Fatal(err)
	}
	_, err := e.ImportDay(ctx, day, func(yield func(logstore.LogLine, error) bool) {
		if err := e.write.Exec(ctx, `INSERT INTO `+e.own.Table()+` (instance, claimed, beat, released) SELECT 'other', now64(6, 'UTC') - toIntervalSecond(60), now64(6, 'UTC') + toIntervalSecond(60), 0`); err != nil {
			t.Error(err)
		}
		for end := time.Now().Add(5 * time.Second); e.owned() == nil && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		yield(someLines(day, "ds", 1)[0], nil)
	})
	if !errors.Is(err, ErrLostOwnership) {
		t.Errorf("the import ended with %v", err)
	}
	if n, err := e.CountDay(ctx, day); err != nil || n != 3 {
		t.Errorf("the day holds %d lines, want 3: %v", n, err)
	}
	if err := e.dropPartition(ctx, day); !errors.Is(err, ErrLostOwnership) {
		t.Errorf("a drop ended with %v", err)
	}
}

// An export takes as long as the engine that takes its lines needs, which for a day of tens
// of millions of lines is longer than a page's read may take (#382).
func TestAnExportOutlivesTheReadLimit(t *testing.T) {
	old := readLimit
	readLimit = 1
	t.Cleanup(func() { readLimit = old })
	e := open(t, clickhousetest.NewDatabase(t))
	ctx := context.Background()
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	// More than the connection buffers, so the server has to wait for the reader.
	const lines = 400_000
	if err := e.write.Exec(ctx, `INSERT INTO `+e.table()+` (id, time, received, source, message)
		SELECT number + 1, toDateTime64('2026-11-18 01:00:00', 6, 'UTC'), toDateTime64('2026-11-18 01:00:00', 6, 'UTC'), 'ds', randomPrintableASCII(150) FROM numbers(?)`, lines); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, err := range e.ExportDay(ctx, day) {
		if err != nil {
			t.Fatalf("after %d lines: %v", n, err)
		}
		if n++; n == 1 {
			time.Sleep(time.Duration(readLimit)*time.Second + 2*time.Second) // a reader that is busy
		}
	}
	if n != lines {
		t.Errorf("exported %d lines, want %d", n, lines)
	}
}
