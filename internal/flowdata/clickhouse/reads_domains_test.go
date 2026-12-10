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
