package clickhouse

import (
	"context"
	"net/netip"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// domainsOf reads back the domain of every stored Flow, by "peer@minute".
func domainsOf(t *testing.T, s *Store) map[string]string {
	t.Helper()
	rows, err := s.read.Query(ctx, `SELECT ifNull(peer, ''), end_ts, domain FROM `+s.qual("flows"))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var peer, domain string
		var end time.Time
		if err := rows.Scan(&peer, &end, &domain); err != nil {
			t.Fatal(err)
		}
		out[peer+"@"+end.UTC().Format("15:04")] = domain
	}
	return out
}

// FillDomains reads the Flows back through a read the suite's case needs Flows (#229) for,
// so the rows are checked here.
func TestFillDomains(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	flowTo := func(dir flow.Direction, when time.Time, peer string) flow.Flow {
		return instantFlow(dir, "192.168.88.44", peer, 443, when, flow.MAC{})
	}
	named := flowTo(flow.DirectionOutbound, t0, "198.51.100.5")
	named.Domain = "five.example"
	dup := flowTo(flow.DirectionOutbound, t0, "198.51.100.2") // two Flows with one key are both named
	if err := s.Write(ctx, []flow.Flow{
		flowTo(flow.DirectionOutbound, t0, "198.51.100.2"), dup,
		flowTo(flow.DirectionInbound, t0, "198.51.100.3"),
		flowTo(flow.DirectionOutbound, t0, "198.51.100.4"), // looked up by nobody
		named, flowTo(flow.DirectionInternal, t0, "192.168.88.45"),
		flowTo(flow.DirectionOutbound, t0.Add(-time.Hour), "198.51.100.2"), // before the window
	}); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"198.51.100.2": "two.example", "198.51.100.3": "three.example", "198.51.100.5": "other.example", "192.168.88.45": "laptop.lan"}
	var asked []string
	fill := func() int {
		t.Helper()
		asked = nil
		n, err := s.FillDomains(ctx, t0.Add(-10*time.Minute), func(local, remote netip.Addr, start time.Time) string {
			asked = append(asked, remote.String())
			if local != netip.MustParseAddr("192.168.88.44") || !start.Equal(t0) {
				t.Errorf("asked for %s -> %s at %s", local, remote, start)
			}
			return names[remote.String()]
		})
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(asked)
		return n
	}
	if n := fill(); n != 3 {
		t.Errorf("filled %d Flows, want 3", n)
	}
	if want := []string{"198.51.100.2", "198.51.100.3", "198.51.100.4"}; !slices.Equal(asked, want) {
		t.Errorf("asked about %v, want the recent unnamed Inbound and Outbound Flows' keys %v", asked, want)
	}
	want := map[string]string{
		"198.51.100.2@12:00": "two.example", "198.51.100.3@12:00": "three.example", "198.51.100.4@12:00": "",
		"198.51.100.5@12:00": "five.example", "192.168.88.45@12:00": "", "198.51.100.2@11:00": "",
	}
	if got := domainsOf(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("domains:\n got %v\nwant %v", got, want)
	}
	// A second call finds only the Flow nobody had a name for, and the scratch table is
	// not left holding names.
	if n := fill(); n != 0 || !slices.Equal(asked, []string{"198.51.100.4"}) {
		t.Errorf("second call: %d filled, asked %v", n, asked)
	}
	var left uint64
	if err := s.read.QueryRow(ctx, `SELECT count() FROM `+s.fillTable()).Scan(&left); err != nil || left != 0 {
		t.Errorf("scratch table holds %d rows (%v)", left, err)
	}
	// A name that arrives later is filled by the next call.
	names["198.51.100.4"] = "four.example"
	if n := fill(); n != 1 {
		t.Errorf("late name: filled %d, want 1", n)
	}
}

// A failed or cancelled call leaves nothing that the next one trips on.
func TestFillDomainsAfterACancelledCall(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if err := s.Write(ctx, []flow.Flow{instantFlow(flow.DirectionOutbound, "192.168.88.44", "198.51.100.2", 443, t0, flow.MAC{})}); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	var once sync.Once
	_, err := s.FillDomains(cctx, t0.Add(-time.Minute), func(netip.Addr, netip.Addr, time.Time) string {
		once.Do(cancel)
		return "two.example"
	})
	if err == nil {
		t.Fatal("a cancelled call succeeded")
	}
	n, err := s.FillDomains(ctx, t0.Add(-time.Minute), func(netip.Addr, netip.Addr, time.Time) string { return "two.example" })
	if err != nil || n != 1 {
		t.Fatalf("after a cancelled call: %d %v", n, err)
	}
	if got := domainsOf(t, s)["198.51.100.2@12:00"]; got != "two.example" {
		t.Errorf("domain %q", got)
	}
	var pending uint64
	if err := s.read.QueryRow(ctx, `SELECT count() FROM system.mutations WHERE database = ? AND table = 'flows' AND NOT is_done`, s.db).Scan(&pending); err != nil || pending != 0 {
		t.Errorf("%d mutations pending (%v)", pending, err)
	}
}

// queueStuckFill registers what a FillDomains that died inside its ALTER leaves: a
// mutation on flows that reads a scratch table which no longer exists, held back by
// stopped merges so that it has not failed yet.
func queueStuckFill(t *testing.T, s *Store, table string) {
	t.Helper()
	exec := func(q string) {
		t.Helper()
		if err := s.write.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	stg := s.qual(table)
	exec(`CREATE TABLE ` + stg + ` (local_host String, peer String, start_ts ` + dt + `, name String) ENGINE = Join(ANY, LEFT, local_host, peer, start_ts)`)
	exec(`SYSTEM STOP MERGES ` + s.qual("flows"))
	get := `joinGet('` + s.db + `.` + table + `', 'name', assumeNotNull(local_host), assumeNotNull(peer), start_ts)`
	exec(`ALTER TABLE ` + s.qual("flows") + ` UPDATE domain = ` + get + ` WHERE domain = '' SETTINGS mutations_sync = 0`)
	exec(`DROP TABLE ` + stg + ` SYNC`)
	exec(`SYSTEM START MERGES ` + s.qual("flows"))
}

func pendingMutations(t *testing.T, s *Store) uint64 {
	t.Helper()
	var n uint64
	if err := s.read.QueryRow(ctx, `SELECT count() FROM system.mutations WHERE database = ? AND NOT is_done`, s.db).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A Flowmon that died with its fill mutation queued leaves a mutation that fails for good
// (its scratch table is dropped when the next one opens), and every later mutation of the
// same parts waits behind it. The next Flowmon ends it when it opens.
func TestFillDomainsAfterARestartWithAQueuedFill(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	a, err := Open(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := a.Write(ctx, []flow.Flow{instantFlow(flow.DirectionOutbound, "192.168.88.44", "198.51.100.2", 443, now.Add(-time.Minute), flow.MAC{})}); err != nil {
		t.Fatal(err)
	}
	queueStuckFill(t, a, "stg_0123456789ab_fill")
	a.Close()

	b := open(t, v)
	if n := pendingMutations(t, b); n != 0 {
		t.Fatalf("%d mutations still queued after the restart", n)
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	n, err := b.FillDomains(cctx, now.Add(-10*time.Minute), func(netip.Addr, netip.Addr, time.Time) string { return "two.example" })
	if err != nil || n != 1 {
		t.Fatalf("FillDomains after the restart: %d %v", n, err)
	}
}

// A call stuck behind a mutation it did not start gives up at its deadline and ends its own
// mutation, instead of waiting for ever.
func TestFillDomainsGivesUpAtItsDeadline(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	now := time.Now().UTC()
	if err := s.Write(ctx, []flow.Flow{instantFlow(flow.DirectionOutbound, "192.168.88.44", "198.51.100.2", 443, now.Add(-time.Minute), flow.MAC{})}); err != nil {
		t.Fatal(err)
	}
	// A mutation that fails for good, which no kill of fill mutations matches.
	queueStuckFill(t, s, "scratch_of_another_tool")
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	start := time.Now()
	_, err := s.FillDomains(cctx, now.Add(-10*time.Minute), func(netip.Addr, netip.Addr, time.Time) string { return "two.example" })
	if err == nil || time.Since(start) > 20*time.Second {
		t.Fatalf("FillDomains returned %v after %v; want an error at its deadline", err, time.Since(start))
	}
	var ours uint64
	if err := s.read.QueryRow(ctx, `SELECT count() FROM system.mutations WHERE database = ? AND NOT is_done AND position(command, '_fill') > 0`, s.db).Scan(&ours); err != nil || ours != 0 {
		t.Errorf("%d fill mutations left queued (%v)", ours, err)
	}
	_ = s.write.Exec(ctx, `KILL MUTATION WHERE database = ? SYNC`, s.db)
}
