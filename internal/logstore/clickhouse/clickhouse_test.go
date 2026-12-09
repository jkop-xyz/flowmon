package clickhouse

import (
	"context"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/logstore/logstoretest"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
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

func TestPruneSource(t *testing.T) {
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
	n, err := e.PruneSource(ctx, "flowmon", now.Add(-7*24*time.Hour))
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
	if err := e.conn.Exec(ctx, `INSERT INTO `+e.migrations()+` (version, applied_at) VALUES (?, now64(6, 'UTC'))`, uint32(len(migrations)+1)); err != nil {
		t.Fatal(err)
	}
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
