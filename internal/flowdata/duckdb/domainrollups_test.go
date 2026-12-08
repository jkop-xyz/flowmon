package duckdb

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

func domainFlow(dir flow.Direction, end time.Time, bytes uint64, local, domain string, mac flow.MAC) flow.Flow {
	f := mkFlow(dir, end.Add(-90*time.Second), end, bytes)
	f.Local, f.Src, f.Domain, f.LocalMAC = netip.MustParseAddr(local), netip.MustParseAddr(local), domain, mac
	return f
}

// domainTotal is one Registrable Domain's totals, as the tests compare them.
type domainTotal struct {
	BytesRx, BytesTx    float64
	Flows               uint64
	LocalHosts, Devices int
}

func totalsByDomain(t *testing.T, s *stores, from, to time.Time) map[string]domainTotal {
	t.Helper()
	res, err := s.TopDomains(ctx, flowdata.DomainQuery{From: from, To: to, Limit: flowdata.MaxTopLimit})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]domainTotal{}
	for _, d := range res.Items {
		out[d.Registrable] = domainTotal{d.ReceivedBytes, d.SentBytes, d.Flows, d.LocalHosts, d.Devices}
	}
	return out
}

func TestDomainRollupsCountEachFlowOnceAfterTheDelay(t *testing.T) {
	s := open(t)
	// The first build only marks where counting starts.
	if n, err := s.BuildDomainRollups(ctx, t0); err != nil || n != 0 {
		t.Fatalf("first build: %d %v", n, err)
	}
	flows := []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.10.44", "www.bbc.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 9000, "192.168.10.44", "static.files.bbci.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(2*time.Minute), 4000, "192.168.10.45", "news.bbc.co.uk", flow.MAC{}),
		domainFlow(flow.DirectionOutbound, t0.Add(2*time.Minute), 500, "192.168.10.45", "", flow.MAC{}),
		domainFlow(flow.DirectionInternal, t0.Add(2*time.Minute), 7777, "192.168.10.45", "", flow.MAC{}),
	}
	if err := s.Write(ctx, flows); err != nil {
		t.Fatal(err)
	}
	range_ := func() map[string]domainTotal { return totalsByDomain(t, s, t0.Add(-time.Hour), t0.Add(time.Hour)) }

	// Builds count whole minutes of Flows received at least DomainRollupDelay ago: at
	// +7:00 the minute from +1:00, not yet those received at +2:00.
	if n, err := s.BuildDomainRollups(ctx, t0.Add(time.Minute+flowdata.DomainRollupDelay+59*time.Second)); err != nil || n != 0 {
		t.Errorf("build at +6:59 counted %d (%v); want none", n, err)
	}
	if n, err := s.BuildDomainRollups(ctx, t0.Add(2*time.Minute+flowdata.DomainRollupDelay)); err != nil || n != 2 {
		t.Errorf("build at +7:00 counted %d (%v); want the 2 Flows received at +1:00", n, err)
	}
	if n, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil || n != 2 {
		t.Errorf("build at +10:00 counted %d (%v); want the 2 Inbound and Outbound Flows received at +2:00", n, err)
	}
	got := range_()
	if bbc := got["bbc.co.uk"]; bbc.BytesTx != 1000 || bbc.BytesRx != 4000 || bbc.Flows != 2 || bbc.LocalHosts != 2 || bbc.Devices != 1 {
		t.Errorf("bbc.co.uk: %+v", bbc)
	}
	if got["bbci.co.uk"].BytesRx != 9000 || got[""].BytesTx != 500 || len(got) != 3 {
		t.Errorf("totals %+v", got)
	}

	// Building again counts nothing twice, and compaction keeps the totals.
	if n, _ := s.BuildDomainRollups(ctx, t0.Add(11*time.Minute)); n != 0 {
		t.Errorf("a later build counted %d again", n)
	}
	if err := s.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if after := range_(); after["bbc.co.uk"] != got["bbc.co.uk"] || after[""] != got[""] {
		t.Errorf("after compaction %+v, before %+v", after, got)
	}
	// Hour tables hold the same totals.
	if day := totalsByDomain(t, s, t0.Truncate(24*time.Hour), t0.Truncate(24*time.Hour).Add(24*time.Hour)); day["bbc.co.uk"].BytesRx != 4000 {
		t.Errorf("hour totals %+v", day)
	}

	// Reprocessing recounts the Exporter's Flows without counting them twice.
	if _, _, err := s.Reprocess(ctx, exporter, t0, func(*flow.Flow) {}, nil); err != nil {
		t.Fatal(err)
	}
	if after := range_(); after["bbc.co.uk"].BytesRx != 4000 || after["bbci.co.uk"].BytesRx != 9000 || after[""].BytesTx != 500 {
		t.Errorf("after reprocessing %+v", after)
	}

	// Minute tables go with the minute retention, hour tables with the hour one.
	r := flowdata.DefaultRetention()
	r.Minute = 24 * time.Hour
	dropped, err := s.ApplyRetention(ctx, r, t0.Add(3*24*time.Hour), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	hasDomainMinute := false
	for _, d := range dropped {
		if d == "domain_minute_20261118" {
			hasDomainMinute = true
		}
		if d == "domain_hour_202611" {
			t.Error("dropped the hour table")
		}
	}
	if !hasDomainMinute {
		t.Errorf("dropped %v", dropped)
	}
}

func TestTopDomainsFiltersAndExplorerDomains(t *testing.T) {
	s := open(t)
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.10.44", "www.bbc.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 3000, "192.168.10.45", "news.bbc.co.uk", flow.MAC{}),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 2000, "192.168.10.45", "", flow.MAC{}),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// The Flows last 90 s, so part of them falls in the minute before t0.
	res, err := s.TopDomains(ctx, flowdata.DomainQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), LocalHosts: []string{"192.168.10.45"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 || res.Items[0].Registrable != "bbc.co.uk" || res.Items[0].ReceivedBytes != 3000 || res.TotalBytes != 5000 || res.Count != 1 {
		t.Errorf("one host's domains: %+v", res)
	}
	if res.CountedThrough == nil || !res.CountedThrough.Equal(t0.Add(5*time.Minute)) || res.Since == nil || !res.Since.Equal(t0.Add(-time.Minute)) {
		t.Errorf("counted through %v since %v", res.CountedThrough, res.Since)
	}

	page, err := s.Flows(ctx, flowdata.FlowQuery{From: t0, To: t0.Add(time.Hour), Domain: "bbc.co.uk", Limit: 10})
	if err != nil || page.Total != 2 || page.Items[0].Domain == "" {
		t.Errorf("Flows under bbc.co.uk: %+v %v", page, err)
	}
	page, err = s.Flows(ctx, flowdata.FlowQuery{From: t0, To: t0.Add(time.Hour), Domain: "news.bbc.co.uk", Limit: 10})
	if err != nil || page.Total != 1 {
		t.Errorf("Flows of news.bbc.co.uk: %d %v", page.Total, err)
	}
	page, err = s.Flows(ctx, flowdata.FlowQuery{From: t0, To: t0.Add(time.Hour), NoDomain: true, Limit: 10})
	if err != nil || page.Total != 1 || page.Items[0].Bytes != 2000 {
		t.Errorf("Flows with no domain: %+v %v", page, err)
	}
}

func TestRemoteNames(t *testing.T) {
	s := open(t)
	q := func(at time.Time, client, name string) flowdata.DNSQuery {
		return dnsQuery(at, client, name, "151.101.0.81", "151.101.64.81")
	}
	if err := s.WriteDNS(ctx, []flowdata.DNSQuery{
		q(t0, "192.168.10.44", "www.bbc.co.uk"), q(t0.Add(time.Minute), "192.168.10.45", "www.bbc.co.uk"),
		q(t0.Add(2*time.Minute), "192.168.10.44", "www.reddit.com"),
		dnsQuery(t0, "192.168.10.44", "other.example", "1.2.3.4"),
	}); err != nil {
		t.Fatal(err)
	}
	names, err := s.RemoteNames(ctx, netip.MustParseAddr("151.101.64.81"), t0.Add(-time.Hour), t0.Add(time.Hour), 10)
	if err != nil || len(names) != 2 || names[0].Name != "www.bbc.co.uk" || names[0].Lookups != 2 || names[0].Clients != 2 ||
		!names[0].Last.Equal(t0.Add(time.Minute)) || names[1].Name != "www.reddit.com" {
		t.Errorf("names %+v %v", names, err)
	}
}

// The builder counts Flows every minute, also while a reprocessing job runs. What it
// counted meanwhile must survive the job's rewrite of the Domain Rollup day.
func TestReprocessKeepsDomainRollupsCountedWhileItRuns(t *testing.T) {
	s := open(t)
	d1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d2 := d1.Add(24 * time.Hour)
	at := func(h, m int) time.Time { return d2.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	write := func(end time.Time) {
		t.Helper()
		if err := s.Write(ctx, []flow.Flow{domainFlow(flow.DirectionOutbound, end, 1000, "192.168.88.10", "www.example.com", flow.MAC{})}); err != nil {
			t.Fatal(err)
		}
	}
	build := func(now time.Time) {
		t.Helper()
		if _, err := s.BuildDomainRollups(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	write(d1.Add(23 * time.Hour)) // a day before, so that progress is reported while the job runs
	build(at(0, 10))
	write(at(0, 20))
	build(at(0, 30))
	write(at(0, 40))
	once := false
	_, _, err := s.Reprocess(ctx, exporter, d1, func(*flow.Flow) {}, func(time.Time, int) {
		if !once { // the builder's tick, while the job runs
			once = true
			build(at(0, 50))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !once {
		t.Fatal("the job reported no progress, so the builder never ran in the middle of it")
	}
	// The builder has counted both Flows of the day, which the job must not undo.
	if got := totalsByDomain(t, s, d2, d2.Add(24*time.Hour))["example.com"]; got.BytesTx != 2000 || got.Flows != 2 {
		t.Errorf("Domain Rollups of the day after reprocessing: %+v, want 2 Flows and 2000 bytes", got)
	}
}
