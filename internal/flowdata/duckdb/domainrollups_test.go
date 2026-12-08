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

// Reprocessing recounts the Exporter's Flows without counting them twice, and minute
// tables go with the minute retention, hour tables with the hour one.
func TestDomainRollupsSurviveReprocessingAndFollowRetention(t *testing.T) {
	s := open(t)
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.44", "www.bbc.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(time.Minute), 9000, "192.168.88.44", "static.files.bbci.co.uk", phoneMAC),
		domainFlow(flow.DirectionInbound, t0.Add(2*time.Minute), 4000, "192.168.88.45", "news.bbc.co.uk", flow.MAC{}),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Reprocess(ctx, exporter, t0, func(*flow.Flow) {}, nil); err != nil {
		t.Fatal(err)
	}
	after := totalsByDomain(t, s, t0.Add(-time.Hour), t0.Add(time.Hour))
	if after["bbc.co.uk"].BytesRx != 4000 || after["bbc.co.uk"].BytesTx != 1000 || after["bbci.co.uk"].BytesRx != 9000 {
		t.Errorf("after reprocessing %+v", after)
	}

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
