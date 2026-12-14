package clickhouse

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// The System logs history reads the Flowmon source from the store below the ring.
func TestSystemLogsHistory(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var old []logstore.LogLine
	for i := range 30 {
		old = append(old, logstore.LogLine{Time: base.Add(time.Duration(i-60) * time.Minute), Received: base, Source: logstore.FlowmonSource, Severity: logstore.Info, Message: fmt.Sprint("old ", i)})
	}
	old = append(old, logstore.LogLine{Time: base.Add(-time.Hour), Source: "ds-other", Message: "not Flowmon's"})
	if err := e.Append(ctx, old); err != nil {
		t.Fatal(err)
	}
	ring := ownlog.NewRing(100)
	ring.Add(logstore.LogLine{Time: base, Received: base, Source: logstore.FlowmonSource, Severity: logstore.Info, Message: "in the ring"})
	h := ownlog.History{Ring: ring, Store: e}
	seen := 0
	var cur logstore.Cursor
	for range 20 {
		p, err := h.Search(ctx, logstore.Filter{Limit: 7}, cur)
		if err != nil || p.StoreErr != nil {
			t.Fatalf("%v, %v", err, p.StoreErr)
		}
		seen += len(p.Lines)
		if cur = p.Next; cur == "" {
			break
		}
	}
	if seen != 31 {
		t.Errorf("history showed %d lines, want 30 old and 1 in the ring", seen)
	}
}

// A journal Source's dedup state is rebuilt from the newest lines of the Source and of
// each host: Facets lists the hosts, Tail with no cursor returns the newest of each.
func TestJournalRebuildCalls(t *testing.T) {
	ctx := context.Background()
	e := open(t, clickhousetest.NewDatabase(t))
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var ls []logstore.LogLine
	for i := range 600 {
		ls = append(ls, logstore.LogLine{Time: base.Add(time.Duration(i) * time.Second), Source: "ds-j", Host: fmt.Sprint("h", i%3), Message: "m",
			Fields: map[string]string{"cursor": fmt.Sprint(i)}})
	}
	if err := e.Append(ctx, ls); err != nil {
		t.Fatal(err)
	}
	fc, err := e.Facets(ctx, logstore.Filter{Sources: []string{"ds-j"}}, 10_000)
	if err != nil || len(fc.Hosts) != 3 || fc.Hosts[0].Count != 200 {
		t.Fatalf("hosts %v, %v", fc.Hosts, err)
	}
	for _, h := range fc.Hosts {
		tp, err := e.Tail(ctx, logstore.Filter{Sources: []string{"ds-j"}, Hosts: []string{h.Value}, Limit: logstore.MaxLimit}, "")
		if err != nil || len(tp.Lines) != 200 {
			t.Fatalf("host %s: %d lines, %v", h.Value, len(tp.Lines), err)
		}
	}
}
