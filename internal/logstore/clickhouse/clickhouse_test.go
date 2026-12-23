package clickhouse

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/logstore/logstoretest"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

func open(t *testing.T, v storeengine.Values) *Engine {
	t.Helper()
	e, err := Open(context.Background(), v)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func TestConformance(t *testing.T) {
	clickhousetest.Server(t) // skips without a server
	logstoretest.Run(t, func(t *testing.T) logstore.Engine {
		return open(t, clickhousetest.NewDatabase(t))
	})
}

func linesBefore(source string, cutoff time.Time) logstore.Filter {
	return logstore.Filter{Sources: []string{source}, To: cutoff}
}

func TestDeleteLines(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	line := func(src string, age time.Duration, msg string) logstore.LogLine {
		return logstore.LogLine{Time: now.Add(-age), Received: now, Source: src, Severity: logstore.Info, Message: msg}
	}
	if err := e.Append(ctx, []logstore.LogLine{
		line("flowmon", 10*24*time.Hour, "flowmon old"), line("flowmon", time.Hour, "flowmon new"),
		line("flowmon", 7*24*time.Hour+time.Hour, "flowmon same day as cutoff"),
		line("other", 10*24*time.Hour, "other old"),
	}); err != nil {
		t.Fatal(err)
	}
	n, err := e.DeleteLines(ctx, linesBefore("flowmon", now.Add(-7*24*time.Hour)))
	if err != nil || n != 2 {
		t.Fatalf("pruned %d, %v; want 2", n, err)
	}
	page, err := e.Search(ctx, logstore.Filter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range page.Lines {
		got = append(got, l.Message)
	}
	if len(got) != 2 || got[0] != "flowmon new" || got[1] != "other old" {
		t.Errorf("left %v, want the new Flowmon line and the other source's old one", got)
	}
}

// A delete costs what its day holds: the server reads nothing of the other days.
func TestDeleteLinesReadsItsOwnDaysOnly(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	today := logstore.Day(time.Now())
	for i := range 3 {
		day := today.AddDate(0, 0, -i)
		if err := e.Append(ctx, append(someLines(day, "ds", 5), someLines(day, "other", 5)...)); err != nil {
			t.Fatal(err)
		}
	}
	oldest := today.AddDate(0, 0, -2)
	if n, err := e.DeleteLines(ctx, linesBefore("ds", oldest.AddDate(0, 0, 1))); err != nil || n != 5 {
		t.Fatalf("pruned %d, %v; want the 5 lines of the oldest day", n, err)
	}
	if err := e.write.Exec(ctx, `SYSTEM FLUSH LOGS`); err != nil {
		t.Fatal(err)
	}
	var own, others uint64
	if err := e.read.QueryRow(ctx, `SELECT sumIf(read_rows, partition_id = ?), sumIf(read_rows, partition_id != ?)
		FROM system.part_log WHERE database = ? AND table = 'log_lines' AND event_type = 'MutatePart'`,
		partitionID(oldest), partitionID(oldest), e.db).Scan(&own, &others); err != nil {
		t.Fatal(err)
	}
	if own == 0 || others != 0 {
		t.Errorf("the delete read %d rows of its day and %d of other days, want some and none", own, others)
	}
}

// Flowmon 2.8.0 asked for a delete with IN PARTITION ID. One it left on the server counts as
// a delete of that day too, and no other is asked for.
func TestADeleteOfAnEarlierFlowmonIsWaitedFor(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	day := logstore.Day(time.Now()).AddDate(0, 0, -3)
	if err := e.Append(ctx, someLines(day, "ds", 5)); err != nil {
		t.Fatal(err)
	}
	if err := e.write.Exec(ctx, `SYSTEM STOP MERGES `+e.table()); err != nil {
		t.Fatal(err)
	}
	// What the server makes of DELETE FROM ... IN PARTITION ID, in a form 24.8 takes too.
	if err := e.write.Exec(ctx, `ALTER TABLE `+e.table()+` UPDATE _row_exists = 0 IN PARTITION ID '`+partitionID(day)+`' WHERE source = 'ds' SETTINGS mutations_sync = 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DeleteLines(ctx, linesBefore("ds", day.AddDate(0, 0, 1))); !errors.Is(err, logstore.ErrDeleteQueued) {
		t.Errorf("DeleteLines while the delete waits: %v", err)
	}
	if queued, err := e.unfinished(ctx); err != nil || len(queued) != 1 {
		t.Errorf("deletes that wait: %v, %v; want the earlier one alone", queued, err)
	}
}

// A newer schema than this Flowmon knows is refused, and reopening applies nothing twice.
func TestMigrations(t *testing.T) {
	ctx := context.Background()
	v := clickhousetest.NewDatabase(t)
	e := open(t, v)
	if got, err := e.SchemaVersion(ctx); err != nil || got != len(migrations) {
		t.Fatalf("version %d, %v; want %d", got, err, len(migrations))
	}
	e.Close()
	e = open(t, v)
	if got, _ := e.SchemaVersion(ctx); got != len(migrations) {
		t.Errorf("after reopening: version %d", got)
	}
	if err := e.write.Exec(ctx, `INSERT INTO `+e.migrations()+` (version, applied_at) VALUES (?, now64(6, 'UTC'))`, uint32(len(migrations)+1)); err != nil {
		t.Fatal(err)
	}
	e.Close()
	if _, err := Open(ctx, v); err == nil {
		t.Error("opened a store from a newer Flowmon")
	}
}

// Ids continue after a restart, so Tail never mixes old and new lines.
func TestIDsContinueAfterReopen(t *testing.T) {
	ctx := context.Background()
	v := clickhousetest.NewDatabase(t)
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	e := open(t, v)
	if err := e.Append(ctx, []logstore.LogLine{{Time: base, Message: "one"}, {Time: base, Message: "two"}}); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.Tail(ctx, logstore.Filter{}, "")
	e.Close()
	e = open(t, v)
	if err := e.Append(ctx, []logstore.LogLine{{Time: base.Add(-time.Hour), Message: "three"}}); err != nil {
		t.Fatal(err)
	}
	tp, err := e.Tail(ctx, logstore.Filter{}, cur.Next)
	if err != nil || len(tp.Lines) != 1 || tp.Lines[0].Message != "three" {
		t.Errorf("Tail after reopen: %v, %v", tp.Lines, err)
	}
}

// A batch may span more days than the server's default partitions-per-insert limit.
func TestAppendManyDays(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var ls []logstore.LogLine
	for i := range 150 {
		ls = append(ls, logstore.LogLine{Time: base.AddDate(0, 0, -i), Message: "x"})
	}
	if err := e.Append(ctx, ls); err != nil {
		t.Fatal(err)
	}
	if days, _ := e.Days(ctx); len(days) != 150 {
		t.Errorf("%d days, want 150", len(days))
	}
}

// A zero Received comes back zero, and a time DateTime64 can't hold is refused.
func TestUnrepresentableTimes(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if err := e.Append(ctx, []logstore.LogLine{{Time: at, Message: "no received"}}); err != nil {
		t.Fatal(err)
	}
	p, _ := e.Search(ctx, logstore.Filter{}, "")
	if len(p.Lines) != 1 || !p.Lines[0].Received.IsZero() {
		t.Errorf("Received = %v, want zero", p.Lines)
	}
	if err := e.Append(ctx, []logstore.LogLine{{Time: time.Date(2400, 1, 1, 0, 0, 0, 0, time.UTC)}}); err == nil {
		t.Error("a line from the year 2400 was accepted")
	}
}

// A crash between creating the table and recording the version leaves the table and no
// version. The next Open runs the migration again and must succeed.
func TestMigrationRerunsAfterACrash(t *testing.T) {
	ctx := context.Background()
	v := clickhousetest.NewDatabase(t)
	e := open(t, v)
	if err := e.Append(ctx, []logstore.LogLine{{Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Message: "kept"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.write.Exec(ctx, `TRUNCATE TABLE `+e.migrations()); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e = open(t, v)
	if got, err := e.SchemaVersion(ctx); err != nil || got != len(migrations) {
		t.Fatalf("version %d, %v; want %d", got, err, len(migrations))
	}
	if n, _ := e.CountDay(ctx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)); n != 1 {
		t.Errorf("the rerun lost data: %d lines", n)
	}
}

// Slow reads fill the read pool. An Append must still get a connection at once.
func TestSlowReadsDoNotStarveAppend(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	var wg sync.WaitGroup
	for range 5 { // more than the pool holds
		wg.Go(func() { _ = e.read.Exec(ctx, `SELECT sleep(2)`) })
	}
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	err := e.Append(ctx, []logstore.LogLine{{Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Message: "x"}})
	if err != nil || time.Since(start) > 2*time.Second {
		t.Errorf("Append took %s, err %v, while reads ran", time.Since(start), err)
	}
	wg.Wait()
}

func fastOwnership(t *testing.T) {
	t.Helper()
	beat, stale := chconn.Beat, chconn.Stale
	chconn.Beat, chconn.Stale = 200*time.Millisecond, time.Second
	t.Cleanup(func() { chconn.Beat, chconn.Stale = beat, stale })
}

// Two Flowmons on one database: the second is refused while the first lives, gets in
// once it lets go, and takes over a first that died without letting go.
func TestOneOwnerPerDatabase(t *testing.T) {
	fastOwnership(t)
	ctx := context.Background()
	v := clickhousetest.NewDatabase(t)
	a := open(t, v)
	if _, err := Open(ctx, v); !errors.Is(err, ErrInUse) {
		t.Fatalf("a second Open while the first lives: %v", err)
	}
	if err := a.Append(ctx, []logstore.LogLine{{Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Message: "x"}}); err != nil {
		t.Fatalf("the refused Open disturbed the owner: %v", err)
	}
	a.Close()
	b := open(t, v)
	// b dies without releasing: its heartbeat stops.
	b.own.StopHeartbeat()
	c := open(t, v) // waits for b's claim to go stale
	if err := c.Append(ctx, []logstore.LogLine{{Time: time.Date(2026, 12, 1, 12, 0, 1, 0, time.UTC), Message: "y"}}); err != nil {
		t.Fatal(err)
	}
}

// An owner that stalls past the stale time and finds another Flowmon in its place stops writing.
func TestStalledOwnerStopsWriting(t *testing.T) {
	fastOwnership(t)
	ctx := context.Background()
	v := clickhousetest.NewDatabase(t)
	a := open(t, v)
	// Another instance claims earlier than a, as if a had stalled and it took over.
	if err := a.write.Exec(ctx, `INSERT INTO `+a.own.Table()+` (instance, claimed, beat, released) SELECT 'other', now64(6, 'UTC') - toIntervalSecond(60), now64(6, 'UTC') + toIntervalSecond(60), 0`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !a.own.Lost() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if err := a.Append(ctx, []logstore.LogLine{{Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Message: "x"}}); !errors.Is(err, ErrLostOwnership) {
		t.Errorf("Append after losing the database: %v", err)
	}
	// The write queue refuses lines then, so senders keep theirs, and keeps what it has.
	q := logstore.NewQueue(logstore.NewRouter(a, quiet()), logstore.QueueOptions{Logger: quiet()})
	defer q.Close(ctx)
	var full *logstore.FullError
	if err := q.Append("ds", []logstore.LogLine{{Message: "x"}}); !errors.As(err, &full) || !errors.Is(err, logstore.ErrUnavailable) {
		t.Errorf("the queue after losing the database: %v, want a FullError for ErrUnavailable", err)
	}
}

// Times before 1970 with a fraction of a microsecond stay in their day.
func TestPre1970SubMicrosecond(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	at := time.Date(1969, 12, 31, 23, 59, 59, 999_999_999, time.UTC)
	if err := e.Append(ctx, []logstore.LogLine{{Time: at, Message: "just before"}}); err != nil {
		t.Fatal(err)
	}
	day := time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC)
	if n, _ := e.CountDay(ctx, day); n != 1 {
		t.Errorf("CountDay(1969-12-31) = %d, want 1", n)
	}
	p, _ := e.Search(ctx, logstore.Filter{}, "")
	if len(p.Lines) != 1 || !p.Lines[0].Time.Equal(at.Truncate(time.Microsecond)) {
		t.Errorf("got %v, want the time cut to the microsecond", p.Lines)
	}
}

// A dropped day leaves Days at once. The server drops a partition by covering its parts with
// empty ones and removes those in the background; with remove_empty_parts off it keeps them,
// which a busy server does for a while too.
func TestADroppedDayLeavesDaysAtOnce(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := e.Append(ctx, []logstore.LogLine{{Time: day.Add(12 * time.Hour), Message: "x"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.write.Exec(ctx, `ALTER TABLE `+e.table()+` MODIFY SETTING remove_empty_parts = 0`); err != nil {
		t.Fatal(err)
	}
	if err := e.DropDay(ctx, day); err != nil {
		t.Fatal(err)
	}
	if days, err := e.Days(ctx); err != nil || len(days) != 0 {
		t.Errorf("%d days after the drop (%v)", len(days), err)
	}
}
