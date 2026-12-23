package flowdatatest

import (
	"errors"
	"math"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var edgeCases = []testCase{
	{"AnEmptyEngineAnswersEmpty", testEmptyEngine},
	{"EmptyBatchesAreNoOps", testEmptyBatches},
	{"PortsAndProtocolsAtTheirLimits", testPortLimits},
	{"TimesInOtherZonesAreTheSameInstants", testZones},
}

// Every read of an engine with nothing in it is an answer with nothing in it, not an error.
func testEmptyEngine(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	from, to := t0.Add(-time.Hour), t0
	if p, err := s.Flows(ctx, flowdata.FlowQuery{From: from, To: to}); err != nil || p.Total != 0 || len(p.Items) != 0 || p.RawFrom != nil {
		t.Errorf("Flows %+v %v", p, err)
	}
	if _, err := s.Flow(ctx, "x"); !errors.Is(err, flowdata.ErrNotFound) {
		t.Errorf("Flow %v", err)
	}
	for _, dim := range []flowdata.TopDimension{flowdata.TopLocalHosts, flowdata.TopProtocols, flowdata.TopServicePorts, flowdata.TopCountries,
		flowdata.TopASNs, flowdata.TopRemoteIPs, flowdata.TopDevices} {
		if r, err := s.Top(ctx, flowdata.TopQuery{Dimension: dim, From: from, To: to}); err != nil || len(r.Items) != 0 || r.TotalBytes != 0 || r.Count != 0 {
			t.Errorf("Top %s: %+v %v", dim, r, err)
		}
	}
	if r, err := s.UsageNow(ctx, from, to, nil, 5, flowdata.Devices{}); err != nil || len(r.Devices) != 0 || len(r.Domains) != 0 {
		t.Errorf("UsageNow %+v %v", r, err)
	}
	if r, err := s.MinuteTraffic(ctx, flowdata.TrafficNetwork, from, to, false, "", flowdata.Devices{}); err != nil || len(r) != 0 {
		t.Errorf("MinuteTraffic %+v %v", r, err)
	}
	q := flowdata.HostQuery{Host: prefix("192.168.88.5"), From: from, To: to}
	if r, err := s.HostDetail(ctx, q); err != nil || r.ReceivedBytes != 0 || len(r.Addresses) != 0 {
		t.Errorf("HostDetail %+v %v", r, err)
	}
	if r, err := s.HostTraffic(ctx, q); err != nil || len(r.Points) == 0 {
		t.Errorf("HostTraffic %v %v", len(r.Points), err)
	}
	q.Host = prefix("192.168.88.0/24") // an address alone is its own address; a prefix has the addresses that had traffic
	if r, err := s.HostAddresses(ctx, q); err != nil || len(r) != 0 {
		t.Errorf("HostAddresses %v %v", r, err)
	}
	if r, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: from, To: to, Now: t0}); err != nil || len(r.Items) != 0 || r.Count != 0 {
		t.Errorf("TopRemoteIPs %+v %v", r, err)
	}
	if r, err := s.RemoteIP(ctx, addr("198.51.100.1"), flowdata.RemoteQuery{From: from, To: to, Now: t0}); err != nil || len(r.LocalHosts) != 0 {
		t.Errorf("RemoteIP %+v %v", r, err)
	}
	if r, err := s.TopDomains(ctx, flowdata.DomainQuery{From: from, To: to}); err != nil || len(r.Items) != 0 || r.CountedThrough != nil || r.Since != nil {
		t.Errorf("TopDomains %+v %v", r, err)
	}
	if r, err := s.DNSQueries(ctx, from, to, 10); err != nil || len(r) != 0 {
		t.Errorf("DNSQueries %v %v", r, err)
	}
	if r, err := s.DNSServers(ctx, flowdata.DNSServersQuery{From: from, To: to, LocalHosts: []string{"192.168.88.44"}}); err != nil || len(r) != 0 {
		t.Errorf("DNSServers %v %v", r, err)
	}
	if r, err := s.DNSUses(ctx, from, to, flowdata.Devices{}); err != nil || len(r) != 0 {
		t.Errorf("DNSUses %v %v", r, err)
	}
	if r, err := s.BusyMACs(ctx, from, to); err != nil || len(r) != 0 {
		t.Errorf("BusyMACs %v %v", r, err)
	}
	if r, _, err := s.InterfaceSeries(ctx, "sw1", 1, from, to); err != nil || len(r) != 0 {
		t.Errorf("InterfaceSeries %v %v", r, err)
	}
	if r, err := s.InterfacesNow(ctx, "sw1", t0); err != nil || len(r) != 0 {
		t.Errorf("InterfacesNow %v %v", r, err)
	}
	if r, err := s.InterfacePeaks(ctx, []flowdata.InterfaceRef{{Source: "sw1", IfIndex: 1}}, from, to, time.Hour); err != nil || len(r) != 0 {
		t.Errorf("InterfacePeaks %v %v", r, err)
	}
	if r, err := s.SNMPHours(ctx, exporter, "ether1", from, to); err != nil || len(r) != 0 {
		t.Errorf("SNMPHours %v %v", r, err)
	}
	if r, err := s.FlowBytesByInterface(ctx, exporter, 1, from, to); err != nil || len(r) != 0 {
		t.Errorf("FlowBytesByInterface %v %v", r, err)
	}
	if r, err := s.LatestHealth(ctx, ""); err != nil || len(r) != 0 {
		t.Errorf("LatestHealth %v %v", r, err)
	}
	if r, _, err := s.HealthSeries(ctx, "ap", from, to); err != nil || len(r) != 0 {
		t.Errorf("HealthSeries %v %v", r, err)
	}
	for _, src := range []flowdata.SeenSource{flowdata.SeenFromRollups, flowdata.SeenFromDomains, flowdata.SeenFromFlows} {
		if r, err := s.ObserveSeen(ctx, src, flowdata.Minute, from, to, flowdata.Devices{}); err != nil || len(r) != 0 {
			t.Errorf("ObserveSeen %s: %v %v", src, r, err)
		}
	}
	if r, err := s.SeenOf(ctx, phoneMAC.String(), nil, 0); err != nil || len(r) != 0 {
		t.Errorf("SeenOf %v %v", r, err)
	}
	if unseen, known, err := s.UnseenOf(ctx, nil, t0, flowdata.Devices{}); err != nil || len(unseen) != 0 || len(known) != 0 {
		t.Errorf("UnseenOf %v %v %v", unseen, known, err)
	}
	if r, err := s.OldestRollup(ctx); err != nil || !r.IsZero() {
		t.Errorf("OldestRollup %v %v", r, err)
	}
	if r, _, err := s.LatestDNS(ctx, "a1", time.Minute); err != nil || !r.IsZero() {
		t.Errorf("LatestDNS %v %v", r, err)
	}
	if s.ASNName(64496) != "" {
		t.Errorf("an ASN Owner out of nowhere: %q", s.ASNName(64496))
	}
	if n, err := s.BuildTopRemote(ctx, t0, time.Minute); err != nil || n != 0 {
		t.Errorf("BuildTopRemote %d %v", n, err)
	}
	if n, err := s.BuildDomainRollups(ctx, t0); err != nil || n != 0 {
		t.Errorf("BuildDomainRollups %d %v", n, err)
	}
	must(t, s.Compact(ctx))
}

func testEmptyBatches(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	must(t, s.Write(ctx, nil))
	must(t, s.WriteDNS(ctx, nil))
	must(t, s.WriteInterfaceSamples(ctx, nil))
	must(t, s.RecordSeen(ctx, nil))
	for _, tb := range flowdata.Tables {
		days, err := s.Days(ctx, tb)
		must(t, err)
		eq(t, string(tb)+" days", len(days), 0)
	}
	// A Flow with no Local Host (transit) is raw only: no Rollup, and a Rollup is not made for Uncounted either.
	transit := at(flow.DirectionTransit, "192.168.88.44", "198.51.100.1", 443, t0, t0, 1)
	transit.Local, transit.Peer = netip.Addr{}, netip.Addr{}
	must(t, s.Write(ctx, []flow.Flow{transit}))
	eq(t, "raw days", len(rows(t, s, flowdata.TableFlows, t0.Truncate(24*time.Hour))), 1)
	eq(t, "Rollup rows", len(rows(t, s, flowdata.TableRollupMinute, t0.Truncate(24*time.Hour))), 0)
}

// Service Ports and protocols at 0 and at the top of their range are values, not gaps.
func testPortLimits(t *testing.T, newEngine NewEngine) {
	mk := func(proto uint8, local, peer uint16, bytes uint64) flow.Flow {
		f := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", peer, t0.Add(-30*time.Minute), bytes)
		f.Protocol, f.LocalPort, f.SrcPort = proto, local, local
		return f
	}
	s := load(t, newEngine,
		mk(255, math.MaxUint16, math.MaxUint16, 1000), // the top of both ranges: its service is the lower port, 65535
		mk(1, 0, 0, 500),             // ICMP has no ports
		mk(0, 0, 0, 100),             // protocol 0
		mk(6, 0, math.MaxUint16, 50), // one port is 0: the service is the other
		mk(6, math.MaxUint16, 0, 20),
	)
	ports := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopServicePorts})
	var got [][3]uint64
	for _, it := range ports.Items {
		got = append(got, [3]uint64{uint64(it.Protocol), uint64(it.ServicePort), uint64(it.TotalBytes)})
	}
	eq(t, "service ports", got, [][3]uint64{{255, 65535, 1000}, {1, 0, 500}, {0, 0, 100}, {6, 65535, 70}})
	protos := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopProtocols})
	got = nil
	for _, it := range protos.Items {
		got = append(got, [3]uint64{uint64(it.Protocol), 0, uint64(it.TotalBytes)})
	}
	eq(t, "protocols", got, [][3]uint64{{255, 0, 1000}, {1, 0, 500}, {0, 0, 100}, {6, 0, 70}})
	// And in the raw Flow list, the filters take them.
	list := func(q flowdata.FlowQuery) int {
		q.From, q.To = t0.Add(-time.Hour), t0
		p, err := s.Flows(ctx, q)
		must(t, err)
		return p.Total
	}
	eq(t, "protocol 255", list(flowdata.FlowQuery{Protocol: 255, HasProtocol: true}), 1)
	eq(t, "protocol 0", list(flowdata.FlowQuery{Protocol: 0, HasProtocol: true}), 1)
	eq(t, "port 65535", list(flowdata.FlowQuery{Port: math.MaxUint16}), 3)
}

// The same instant written, asked for and listed in any zone is the same, and a day is a UTC day.
func testZones(t *testing.T, newEngine NewEngine) {
	east, west := time.FixedZone("UTC+14", 14*3600), time.FixedZone("UTC-12", -12*3600)
	// 23:30 on the 18th in UTC+14 is 09:30 UTC on the 18th; 23:30 in UTC-12 is 11:30 UTC on the 19th.
	a := time.Date(2026, 11, 18, 23, 30, 0, 0, east)
	b := time.Date(2026, 11, 18, 23, 30, 0, 0, west)
	s := load(t, newEngine, instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, a, 100), instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, b, 200))
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: a.Add(-time.Hour).In(west), To: b.Add(time.Hour).In(east), Sort: flowdata.SortEnd, Asc: true})
	must(t, err)
	if len(p.Items) != 2 || !p.Items[0].End.Equal(a) || !p.Items[1].End.Equal(b) || p.Items[0].End.Location() != time.UTC {
		t.Fatalf("flows %+v", p.Items)
	}
	days, err := s.Days(ctx, flowdata.TableFlows)
	must(t, err)
	eq(t, "days", days, []time.Time{time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC), midnight})
	hosts := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: a.Add(-time.Hour).In(west), To: a.Add(time.Hour).In(east)})
	eq(t, "traffic of the first hour", hosts.TotalBytes, 100.0)
}
