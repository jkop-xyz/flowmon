package flowdatatest

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var domainCases = []testCase{
	{"DomainRollupsCountEachFlowOnceAfterTheDelay", testDomainRollups},
	{"DomainRollupsCountOnceWhereverABuildEnded", testDomainBuildCut},
	{"DomainRollupsCountAnExporterWhoseClockIsAhead", testDomainsAhead},
	{"TopDomainsFiltersAndTies", testTopDomains},
	{"FlowsFilterByDomain", testFlowsByDomain},
	{"FillDomainsNamesOnlyRecentUnnamedFlows", testFillDomains},
	{"RemoteNames", testRemoteNames},
}

// domainFlow is a 90 s Flow of a Local Host to or from a name, ending at end.
func domainFlow(dir flow.Direction, end time.Time, bytes uint64, local, domain string, mac flow.MAC) flow.Flow {
	return withDomain(withMAC(at(dir, local, "198.51.100.1", 443, end.Add(-90*time.Second), end, bytes), mac), domain)
}

type domainTotal struct {
	Rx, Tx              float64
	Flows               uint64
	LocalHosts, Devices int
}

func totalsByDomain(t *testing.T, s flowdata.Store, from, to time.Time) map[string]domainTotal {
	t.Helper()
	res, err := s.TopDomains(ctx, flowdata.DomainQuery{From: from, To: to, Limit: flowdata.MaxTopLimit})
	must(t, err)
	out := map[string]domainTotal{}
	for _, d := range res.Items {
		out[d.Registrable] = domainTotal{d.ReceivedBytes, d.SentBytes, d.Flows, d.LocalHosts, d.Devices}
	}
	return out
}

func testDomainRollups(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	built, err := s.DomainRollupsBuilt(ctx)
	must(t, err)
	if !built.IsZero() {
		t.Errorf("built through %v before any build", built)
	}
	// The first build only marks where counting starts.
	n, err := s.BuildDomainRollups(ctx, t0)
	must(t, err)
	eq(t, "first build", n, 0)
	must(t, s.Write(ctx, []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.44", "www.bbc.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 9000, "192.168.88.44", "static.files.bbci.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(2*time.Minute), 4000, "192.168.88.45", "news.bbc.co.uk", flow.MAC{}),
		domainFlow(flow.DirectionOutbound, t0.Add(2*time.Minute), 500, "192.168.88.45", "", flow.MAC{}),
		domainFlow(flow.DirectionInternal, t0.Add(2*time.Minute), 7777, "192.168.88.45", "", flow.MAC{}),
	}))
	rng := func() map[string]domainTotal { return totalsByDomain(t, s, t0.Add(-time.Hour), t0.Add(time.Hour)) }

	// Builds count whole minutes of Flows received at least DomainRollupDelay ago: at +7:00
	// the minute from +1:00, not yet those received at +2:00.
	build := func(now time.Time) int {
		t.Helper()
		n, err := s.BuildDomainRollups(ctx, now)
		must(t, err)
		return n
	}
	eq(t, "build at +6:59", build(t0.Add(time.Minute+flowdata.DomainRollupDelay+59*time.Second)), 0)
	eq(t, "build at +7:00: the 2 Flows received at +1:00", build(t0.Add(2*time.Minute+flowdata.DomainRollupDelay)), 2)
	eq(t, "build at +10:00: the 2 Flows (Internal ones have no domain) received at +2:00", build(t0.Add(10*time.Minute)), 2)
	got := rng()
	eq(t, "bbc.co.uk", got["bbc.co.uk"], domainTotal{Rx: 4000, Tx: 1000, Flows: 2, LocalHosts: 2, Devices: 1})
	eq(t, "bbci.co.uk", got["bbci.co.uk"].Rx, 9000.0)
	eq(t, "no domain", got[""].Tx, 500.0)
	eq(t, "domains", len(got), 3)
	built, err = s.DomainRollupsBuilt(ctx)
	must(t, err)
	sameTime(t, "built through", built, t0.Add(5*time.Minute))

	eq(t, "a later build counts nothing again", build(t0.Add(11*time.Minute)), 0)
	must(t, s.Compact(ctx))
	eq(t, "after Compact", rng(), got)
	// Hour tables hold the same totals.
	day := totalsByDomain(t, s, t0.Truncate(24*time.Hour), t0.Truncate(24*time.Hour).Add(24*time.Hour))
	eq(t, "a day, by hours", day["bbc.co.uk"].Rx, 4000.0)
}

// domainSent sums what the Domain Rollups of each kind hold as sent, by Registrable Domain,
// over the days in [from, to].
func domainSent(t *testing.T, s flowdata.Store, from, to time.Time) (minutes, hours map[string]float64) {
	t.Helper()
	sum := func(tb flowdata.Table) map[string]float64 {
		out := map[string]float64{}
		for d := from.Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
			rs := rows(t, s, tb, d)
			names, sent := column(t, tb, rs, "registrable"), column(t, tb, rs, "bytes_tx")
			for i := range rs {
				out[names[i].(string)] += sent[i].(float64)
			}
		}
		return out
	}
	return sum(flowdata.TableDomainMinute), sum(flowdata.TableDomainHour)
}

// fuse is a context that ends when it has been asked about left times.
type fuse struct {
	context.Context
	cancel context.CancelFunc
	left   atomic.Int64
}

func newFuse(n int) *fuse {
	f := &fuse{}
	f.Context, f.cancel = context.WithCancel(ctx)
	f.left.Store(int64(n))
	return f
}

func (f *fuse) burn() {
	if f.left.Add(-1) == 0 {
		f.cancel()
	}
}

func (f *fuse) Done() <-chan struct{} { f.burn(); return f.Context.Done() }
func (f *fuse) Err() error            { f.burn(); return f.Context.Err() }

// A build that ended at any point, as a shutdown or a server that went away ends it, is made
// good by the next one, a minute later: its Flows are in the minute and in the hour Domain
// Rollups once. A Reprocess that comes first changes nothing about that.
func testDomainBuildCut(t *testing.T, newEngine NewEngine) {
	t.Run("ThenABuild", func(t *testing.T) { domainBuildCut(t, newEngine(t), func() {}) })
	t.Run("ThenAReprocess", func(t *testing.T) {
		s := newEngine(t)
		rb, ok := s.(flowdata.ReprocessStore)
		if !ok {
			t.Skip("the engine can't reprocess")
		}
		domainBuildCut(t, s, func() { must(t, rb.RebuildDomainRollups(ctx, exporter, t0.Truncate(24*time.Hour))) })
	})
}

func domainBuildCut(t *testing.T, s flowdata.Store, between func()) {
	t.Helper()
	now := t0
	_, err := s.BuildDomainRollups(ctx, now)
	must(t, err)
	want := map[string]float64{}
	// Until a build is done before its fuse burns down.
	for cut, whole := 1, false; !whole; cut++ {
		if cut > 1000 {
			t.Fatal("a build never gets done")
		}
		name := fmt.Sprintf("cut%d.example", cut)
		must(t, s.Write(ctx, []flow.Flow{domainFlow(flow.DirectionOutbound, now, 1000, "192.168.88.44", name, phoneMAC)}))
		want[name] = 1000
		now = now.Add(10 * time.Minute)
		f := newFuse(cut)
		_, err := s.BuildDomainRollups(f, now)
		f.cancel()
		whole = err == nil && f.left.Load() > 0
		between()
		now = now.Add(time.Minute)
		_, err = s.BuildDomainRollups(ctx, now)
		must(t, err)
	}
	minutes, hours := domainSent(t, s, t0, now)
	for name, sent := range want {
		if !near(minutes[name], sent) || !near(hours[name], sent) {
			t.Errorf("%s sent %v: %v by minutes and %v by hours", name, sent, minutes[name], hours[name])
		}
	}
}

// A router whose clock is set to local time dates its Flows up to 14 hours ahead, and ingest
// keeps them. Domain Rollups count them as Rollups do, also over midnight.
func testDomainsAhead(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	_, err := s.BuildDomainRollups(ctx, t0)
	must(t, err)
	want := map[string]float64{}
	var flows []flow.Flow
	for _, ahead := range []time.Duration{0, time.Hour, 2 * time.Hour, 11 * time.Hour, 14 * time.Hour, flow.FutureLimit} {
		f := domainFlow(flow.DirectionOutbound, t0.Add(ahead), 1000, "192.168.88.44", fmt.Sprintf("ahead%d.example", int(ahead.Minutes())), phoneMAC)
		f.Received = t0
		flows = append(flows, f)
		want[f.Domain] = 1000
	}
	must(t, s.Write(ctx, flows))
	n, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute))
	must(t, err)
	eq(t, "Flows counted", n, len(flows))
	minutes, hours := domainSent(t, s, t0, t0.Add(flow.FutureLimit))
	for name, sent := range want {
		if !near(minutes[name], sent) || !near(hours[name], sent) {
			t.Errorf("%s sent %v: %v by minutes and %v by hours", name, sent, minutes[name], hours[name])
		}
	}
}

func testTopDomains(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	_, err := s.BuildDomainRollups(ctx, t0)
	must(t, err)
	must(t, s.Write(ctx, []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.44", "www.bbc.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 3000, "192.168.88.45", "news.bbc.co.uk", flow.MAC{}),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 2000, "192.168.88.45", "", flow.MAC{}),
	}))
	_, err = s.BuildDomainRollups(ctx, t0.Add(10*time.Minute))
	must(t, err)
	// The Flows last 90 s, so part of them falls in the minute before t0.
	res, err := s.TopDomains(ctx, flowdata.DomainQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), LocalHosts: []string{"192.168.88.45"}})
	must(t, err)
	if len(res.Items) != 2 || res.Items[0].Registrable != "bbc.co.uk" || res.Items[0].ReceivedBytes != 3000 || res.Items[1].Registrable != "" ||
		res.TotalBytes != 5000 || res.Count != 1 {
		t.Errorf("one host's domains: %+v", res)
	}
	if res.CountedThrough == nil || !res.CountedThrough.Equal(t0.Add(5*time.Minute)) || res.Since == nil || !res.Since.Equal(t0.Add(-time.Minute)) {
		t.Errorf("counted through %v since %v", res.CountedThrough, res.Since)
	}
	none, err := s.TopDomains(ctx, flowdata.DomainQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), LocalHosts: []string{}})
	must(t, err)
	eq(t, "no hosts", len(none.Items), 0)

	// Equal traffic is ranked by name, and a limit keeps the first.
	m := newEngine(t)
	_, err = m.BuildDomainRollups(ctx, t0)
	must(t, err)
	var fs []flow.Flow
	for _, d := range []string{"c.example", "a.example", "b.example"} {
		fs = append(fs, domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 100, "192.168.88.44", "www."+d, phoneMAC))
	}
	must(t, m.Write(ctx, fs))
	_, err = m.BuildDomainRollups(ctx, t0.Add(10*time.Minute))
	must(t, err)
	for limit, want := range map[int]string{0: "a.example b.example c.example", 2: "a.example b.example"} {
		r, err := m.TopDomains(ctx, flowdata.DomainQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), Limit: limit})
		must(t, err)
		var names string
		for i, it := range r.Items {
			if i > 0 {
				names += " "
			}
			names += it.Registrable
		}
		eq(t, fmt.Sprint("ties, limit ", limit), names, want)
	}
}

func testFlowsByDomain(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine,
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.44", "www.bbc.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 3000, "192.168.88.45", "news.bbc.co.uk", flow.MAC{}),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 2000, "192.168.88.45", "", flow.MAC{}),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 100, "192.168.88.45", "notbbc.co.uk", flow.MAC{}),
	)
	count := func(q flowdata.FlowQuery) flowdata.FlowPage {
		q.From, q.To, q.Limit = t0, t0.Add(time.Hour), 10
		p, err := s.Flows(ctx, q)
		must(t, err)
		return p
	}
	eq(t, "under bbc.co.uk (not notbbc.co.uk)", count(flowdata.FlowQuery{Domain: "bbc.co.uk"}).Total, 2)
	eq(t, "news.bbc.co.uk", count(flowdata.FlowQuery{Domain: "news.bbc.co.uk"}).Total, 1)
	none := count(flowdata.FlowQuery{NoDomain: true})
	eq(t, "no domain", [2]any{none.Total, none.Items[0].Bytes}, [2]any{1, uint64(2000)})
}

func testFillDomains(t *testing.T, newEngine NewEngine) {
	peerOf := func(f flow.Flow, peer string) flow.Flow {
		f.Peer, f.Dst = addr(peer), addr(peer)
		return f
	}
	flowTo := func(dir flow.Direction, when time.Time, peer string) flow.Flow {
		return peerOf(instant(dir, "192.168.88.44", "198.51.100.1", 443, when, 10), peer)
	}
	named := withDomain(flowTo(flow.DirectionOutbound, t0, "198.51.100.5"), "five.example")
	internalFlow := flowTo(flow.DirectionInternal, t0, "192.168.88.45")
	s := load(t, newEngine,
		flowTo(flow.DirectionOutbound, t0, "198.51.100.2"),
		flowTo(flow.DirectionInbound, t0, "198.51.100.3"),
		flowTo(flow.DirectionOutbound, t0, "198.51.100.4"), // looked up by nobody
		named, internalFlow,
		flowTo(flow.DirectionOutbound, t0.Add(-time.Hour), "198.51.100.2"), // before the window
	)
	names := map[string]string{"198.51.100.2": "two.example", "198.51.100.3": "three.example", "198.51.100.5": "other.example", "192.168.88.45": "laptop.lan"}
	var asked []string
	n, err := s.FillDomains(ctx, t0.Add(-10*time.Minute), func(local, remote netip.Addr, start time.Time) string {
		asked = append(asked, remote.String())
		if local != addr("192.168.88.44") || !start.Equal(t0) {
			t.Errorf("asked for %s → %s at %s", local, remote, start)
		}
		return names[remote.String()]
	})
	must(t, err)
	eq(t, "filled", n, 2)
	slices.Sort(asked)
	eq(t, "asked about the recent unnamed Inbound and Outbound Flows", asked, []string{"198.51.100.2", "198.51.100.3", "198.51.100.4"})
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-2 * time.Hour), To: t0.Add(time.Hour)})
	must(t, err)
	got := map[string]string{}
	for _, it := range p.Items {
		got[fmt.Sprintf("%s@%s", it.Peer, it.End.Format("15:04"))] = it.Domain
	}
	eq(t, "domains", got, map[string]string{
		"198.51.100.2@12:00": "two.example", "198.51.100.3@12:00": "three.example", "198.51.100.4@12:00": "",
		"198.51.100.5@12:00": "five.example", "192.168.88.45@12:00": "", "198.51.100.2@11:00": "",
	})
}

func testRemoteNames(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	q := func(when time.Time, client, name string) flowdata.DNSQuery {
		return query(when, client, name, "198.51.100.81", "198.51.100.82")
	}
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{
		q(t0, "192.168.88.44", "www.bbc.co.uk"), q(t0.Add(time.Minute), "192.168.88.45", "www.bbc.co.uk"),
		q(t0.Add(2*time.Minute), "192.168.88.44", "www.reddit.com"),
		query(t0, "192.168.88.44", "other.example", "203.0.113.4"),
	}))
	names, err := s.RemoteNames(ctx, addr("198.51.100.82"), t0.Add(-time.Hour), t0.Add(time.Hour), 10)
	must(t, err)
	eq(t, "names", names, []flowdata.RemoteName{
		{Name: "www.bbc.co.uk", Lookups: 2, Clients: 2, Last: t0.Add(time.Minute)},
		{Name: "www.reddit.com", Lookups: 1, Clients: 1, Last: t0.Add(2 * time.Minute)},
	})
	one, err := s.RemoteNames(ctx, addr("198.51.100.82"), t0.Add(-time.Hour), t0.Add(time.Hour), 1)
	must(t, err)
	eq(t, "limit", len(one), 1)
	none, err := s.RemoteNames(ctx, addr("198.51.100.99"), t0.Add(-time.Hour), t0.Add(time.Hour), 10)
	must(t, err)
	eq(t, "unknown address", len(none), 0)
}
