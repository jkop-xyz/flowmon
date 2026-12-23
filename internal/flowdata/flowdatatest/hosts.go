package flowdatatest

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var hostCases = []testCase{
	{"HostDetailAndTraffic", testHostDetail},
	{"HostAddressesByPrefixAndDevice", testHostAddresses},
	{"HostOfADeviceCoversItsAddressesAndMergedMACs", testHostByDevice},
	{"HostRangeErrors", testHostRange},
	{"HostGroupOfThousandsOfAddresses", testHostMany},
	{"DNSServersAndUses", testDNSFlows},
	{"BusyMACs", testBusyMACs},
}

// hostFlows are Flows around Local Host .5, all at 11:30 unless said:
//
//	H1 inbound  .5 ← 198.51.100.1 tcp 443 1000  AU AS64496
//	H2 outbound .5 → 198.51.100.2 tcp 53   100  US AS64497
//	H3 outbound .5 → 198.51.100.4 tcp 53    50  US AS64497, 11:31
//	H4 internal .5 → .20          tcp 445  400
//	H5 internal .21 → .5          tcp 445   70
//	H6 outbound .6 → 198.51.100.1 tcp 443    5  (another address in .5's prefix)
//	H7 outbound 192.168.89.6 → 198.51.100.1 tcp 443 5 (outside it)
func hostFlows() []flow.Flow {
	a := t0.Add(-30 * time.Minute)
	return []flow.Flow{
		withGeo(instant(flow.DirectionInbound, "192.168.88.5", "198.51.100.1", 443, a, 1000), "AU", 64496, "Org A"),
		withGeo(instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.2", 53, a, 100), "US", 64497, "Org B"),
		withGeo(instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.4", 53, a.Add(time.Minute), 50), "US", 64497, "Org B"),
		instant(flow.DirectionInternal, "192.168.88.5", "192.168.88.20", 445, a, 400),
		instant(flow.DirectionInternal, "192.168.88.21", "192.168.88.5", 445, a, 70),
		instant(flow.DirectionOutbound, "192.168.88.6", "198.51.100.1", 443, a, 5),
		instant(flow.DirectionOutbound, "192.168.89.6", "198.51.100.1", 443, a, 5),
	}
}

func testHostDetail(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, hostFlows()...)
	q := flowdata.HostQuery{Host: prefix("192.168.88.5"), From: t0.Add(-time.Hour), To: t0, HostGroups: []netip.Prefix{prefix("192.168.88.20/31")}}
	d, err := s.HostDetail(ctx, q)
	must(t, err)
	// Received: H1 1000 and H5 70. Sent: H2 100, H3 50 and H4 400. With Remote IPs: 1150; with Local Hosts 470.
	// Flows are those it took part in, except Internal ones it received (H5): H1 H2 H3 H4.
	eq(t, "totals", [5]float64{d.ReceivedBytes, d.SentBytes, d.RemoteBytes, d.InternalBytes, d.Flows}, [5]float64{1070, 550, 1150, 470, 4})
	eq(t, "source", d.Source, flowdata.SourceMinute)
	eq(t, "addresses", d.Addresses, []flowdata.HostAddress{{Address: "192.168.88.5", ReceivedBytes: 1070, SentBytes: 550, TotalBytes: 1620}})
	var ports [][3]float64
	for _, p := range d.Ports {
		ports = append(ports, [3]float64{float64(p.ServicePort), p.TotalBytes, p.Flows})
	}
	eq(t, "ports (port, bytes, Flows)", ports, [][3]float64{{443, 1000, 1}, {445, 470, 1}, {53, 150, 2}})
	// .20 and .21 are one group: .5 sent it 400 and received 70.
	if len(d.LocalPeers) != 1 || d.LocalPeers[0].Host != "192.168.88.20/31" || d.LocalPeers[0].Addresses != 2 ||
		d.LocalPeers[0].SentBytes != 400 || d.LocalPeers[0].ReceivedBytes != 70 || d.LocalPeers[0].TotalBytes != 470 {
		t.Errorf("local peers %+v", d.LocalPeers)
	}
	var countries, asns []string
	for _, c := range d.Countries {
		countries = append(countries, c.Country)
	}
	for _, a := range d.ASNs {
		asns = append(asns, a.ASNOrg)
	}
	eq(t, "countries", countries, []string{"AU", "US"})
	eq(t, "US sent", d.Countries[1].SentBytes, 150.0)
	eq(t, "ASN Owners", asns, []string{"Org A", "Org B"})

	// A prefix is several addresses, ranked by traffic.
	q.Host = prefix("192.168.88.0/29")
	p, err := s.HostDetail(ctx, q)
	must(t, err)
	eq(t, "prefix addresses", []string{p.Addresses[0].Address, p.Addresses[1].Address}, []string{"192.168.88.5", "192.168.88.6"})
	eq(t, "second address", p.Addresses[1].TotalBytes, 5.0)

	// Traffic over time: minute steps, rates in bits per second.
	q.Host = prefix("192.168.88.5")
	tr, err := s.HostTraffic(ctx, q)
	must(t, err)
	eq(t, "step, source and points", [3]any{tr.StepS, tr.Source, len(tr.Points)}, [3]any{60.0, flowdata.SourceMinute, 60})
	pt := tr.Points[30]
	sameTime(t, "point time", pt.Time, t0.Add(-30*time.Minute))
	if !near(pt.ReceivedBps, bps(1070, 60)) || !near(pt.SentBps, bps(500, 60)) || !near(tr.Points[31].SentBps, bps(50, 60)) || tr.Points[31].ReceivedBps != 0 {
		t.Errorf("points %+v %+v", pt, tr.Points[31])
	}

	// Nothing for an address without traffic.
	q.Host = prefix("10.9.9.9")
	none, err := s.HostDetail(ctx, q)
	if err != nil || none.ReceivedBytes != 0 || len(none.Ports) != 0 || len(none.Addresses) != 0 {
		t.Errorf("unknown host %+v %v", none, err)
	}
}

func testHostAddresses(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, hostFlows()...)
	q := flowdata.HostQuery{Host: prefix("192.168.88.0/29"), From: t0.Add(-time.Hour), To: t0}
	got, err := s.HostAddresses(ctx, q)
	must(t, err)
	eq(t, "prefix", got, []string{"192.168.88.5", "192.168.88.6"})
	// As a Host Label's group, a prefix leaves out an address with a longer label of its own.
	q.HostGroups = []netip.Prefix{prefix("192.168.88.0/29"), prefix("192.168.88.6")}
	got, err = s.HostAddresses(ctx, q)
	must(t, err)
	eq(t, "group without .6", got, []string{"192.168.88.5"})
	q.Host = prefix("192.168.88.6")
	got, err = s.HostAddresses(ctx, q)
	must(t, err)
	eq(t, "the address alone", got, []string{"192.168.88.6"})
	q.Host = prefix("192.168.77.0/24")
	got, err = s.HostAddresses(ctx, q)
	must(t, err)
	eq(t, "a prefix with no traffic", len(got), 0)
	// An empty list is not "no filter": Top Remote IPs of a Local Host with no traffic is empty, not every Remote IP.
	if got == nil {
		t.Fatal("a prefix with no traffic answers nil, which callers read as no filter")
	}
	res, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: t0, Now: t0, LocalHosts: got})
	must(t, err)
	eq(t, "Remote IPs of a prefix with no traffic", [2]any{len(res.Items), res.TotalBytes}, [2]any{0, 0.0})
}

func testHostByDevice(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, deviceFlows()...)
	q := flowdata.HostQuery{Device: traffic(t, s, phoneMAC, t0.Add(-time.Hour), t0, netip.Addr{}), From: t0.Add(-time.Hour), To: t0}
	addrs, err := s.HostAddresses(ctx, q)
	must(t, err)
	eq(t, "addresses of the phone and its merged MAC", addrs, []string{"192.168.88.44", "192.168.88.45", "192.168.88.46"})
	d, err := s.HostDetail(ctx, q)
	must(t, err)
	// .44 sent 1000 with its MAC and 200 without, which counts as no other Device had .44; .45 received 4000; .46 sent 500.
	eq(t, "totals", [2]float64{d.ReceivedBytes, d.SentBytes}, [2]float64{4000, 1700})
	var rows []string
	for _, a := range d.Addresses {
		rows = append(rows, a.Address)
	}
	eq(t, "addresses by traffic", rows, []string{"192.168.88.45", "192.168.88.44", "192.168.88.46"})
	// Without the merged MAC the phone is .44 and .45.
	alone, err := s.DeviceTraffic(ctx, flowdata.DeviceQuery{MAC: phoneMAC, From: q.From, To: q.To})
	must(t, err)
	q.Device = &alone
	addrs, err = s.HostAddresses(ctx, q)
	must(t, err)
	eq(t, "without the merge", addrs, []string{"192.168.88.44", "192.168.88.45"})
}

func testHostRange(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	for name, r := range map[string][2]time.Time{"empty": {t0, t0}, "too long": {t0, t0.Add(800 * 24 * time.Hour)}} {
		q := flowdata.HostQuery{Host: prefix("192.168.88.5"), From: r[0], To: r[1]}
		if _, err := s.HostDetail(ctx, q); !errors.Is(err, flowdata.ErrInvalidRange) {
			t.Errorf("HostDetail %s: %v", name, err)
		}
		if _, err := s.HostTraffic(ctx, q); !errors.Is(err, flowdata.ErrInvalidRange) {
			t.Errorf("HostTraffic %s: %v", name, err)
		}
	}
}

func testUsageNow(t *testing.T, newEngine NewEngine) {
	at := t0.Add(2 * time.Minute)
	inbound := func(local string, mac flow.MAC, when time.Time, bytes uint64, domain string) flow.Flow {
		return withDomain(withMAC(instant(flow.DirectionInbound, local, "198.51.100.1", 443, when, bytes), mac), domain)
	}
	s := load(t, newEngine,
		inbound("192.168.88.44", phoneMAC, at, 60_000_000, "ipv4-c001.1.oca.nflxvideo.net"),
		inbound("192.168.88.44", phoneMAC, at, 15_000_000, "occ-0.nflxvideo.net"),
		withDomain(withMAC(instant(flow.DirectionOutbound, "192.168.88.45", "198.51.100.1", 443, at, 15_000_000), laptopMAC), "teams.microsoft.com"),
		inbound("192.168.88.99", flow.MAC{}, at, 1_500_000, ""),
		withMAC(instant(flow.DirectionInternal, "192.168.88.44", "192.168.88.20", 445, at, 900_000_000), phoneMAC),
		inbound("192.168.88.44", phoneMAC, t0.Add(-time.Hour), 900_000_000, "old.example.com"), // before the window
	)
	res, err := s.UsageNow(ctx, t0, t0.Add(5*time.Minute), nil, 10, flowdata.Devices{})
	must(t, err)
	// 75 MB in 300 s is 2 Mbit/s; the Internal Flow and the old one don't count.
	if len(res.Devices) != 3 {
		t.Fatalf("devices %+v", res.Devices)
	}
	type dev struct {
		MAC, Host     string
		InBps, OutBps float64
	}
	var got []dev
	for _, d := range res.Devices {
		got = append(got, dev{d.MAC, d.Host, d.InBps, d.OutBps})
	}
	eq(t, "devices", got, []dev{
		{phoneMAC.String(), "192.168.88.44", 2_000_000, 0},
		{laptopMAC.String(), "192.168.88.45", 0, 400_000},
		{"", "192.168.88.99", 40_000, 0},
	})
	type dom struct {
		Domain, MAC, Host string
		InBps, OutBps     float64
	}
	var doms []dom
	for _, d := range res.Domains {
		doms = append(doms, dom{d.Domain, d.TopMAC, d.TopHost, d.InBps, d.OutBps})
	}
	eq(t, "domains", doms, []dom{
		{"nflxvideo.net", phoneMAC.String(), "192.168.88.44", 2_000_000, 0},
		{"microsoft.com", laptopMAC.String(), "192.168.88.45", 0, 400_000},
	})
	sameTime(t, "from", res.From, t0)

	one, err := s.UsageNow(ctx, t0, t0.Add(5*time.Minute), nil, 1, flowdata.Devices{})
	must(t, err)
	eq(t, "limit applies to each list", [2]int{len(one.Devices), len(one.Domains)}, [2]int{1, 1})

	for name, r := range map[string][2]time.Time{"empty": {t0, t0}, "two days": {t0, t0.Add(48 * time.Hour)}} {
		if _, err := s.UsageNow(ctx, r[0], r[1], nil, 10, flowdata.Devices{}); err == nil {
			t.Errorf("a %s window is accepted", name)
		}
	}
}

func testUsageNowGroups(t *testing.T, newEngine NewEngine) {
	at := t0.Add(2 * time.Minute)
	in := func(local string, mac flow.MAC, bytes uint64, domain string) flow.Flow {
		return withDomain(withMAC(instant(flow.DirectionInbound, local, "198.51.100.1", 443, at, bytes), mac), domain)
	}
	s := load(t, newEngine,
		in("2001:db8::a", flow.MAC{}, 30_000_000, "www.example.com"),
		in("2001:db8::b", flow.MAC{}, 15_000_000, "www.example.com"),
		in("192.168.88.44", phoneMAC, 7_500_000, ""),
		// A router hop's MAC counts as none, a merged MAC as its Device.
		in("192.168.88.1", routerMAC, 600_000, ""),
		in("192.168.88.46", privateMAC, 1_500_000, ""),
	)
	devs := flowdata.Devices{Routers: []flow.MAC{routerMAC}, Merged: map[flow.MAC]flow.MAC{privateMAC: phoneMAC}}
	res, err := s.UsageNow(ctx, t0, t0.Add(5*time.Minute), []netip.Prefix{prefix("2001:db8::/64")}, 10, devs)
	must(t, err)
	var got [][3]any
	for _, d := range res.Devices {
		got = append(got, [3]any{d.Host, d.MAC, d.InBps})
	}
	// The /64 is 45 MB (1.2 Mbit/s); the phone and its merged MAC are 9 MB (240 kbit/s); the router's 0.6 MB is by address (16 kbit/s).
	eq(t, "devices", got, [][3]any{
		{"2001:db8::/64", "", 1_200_000.0},
		{"192.168.88.44", phoneMAC.String(), 240_000.0},
		{"192.168.88.1", "", 16_000.0},
	})
	if len(res.Domains) != 1 || res.Domains[0].TopHost != "2001:db8::/64" || res.Domains[0].TopMAC != "" {
		t.Errorf("domains %+v; want the /64 as example.com's top user", res.Domains)
	}
}

// Traffic without a MAC counts for the Device its address had in the window, as in the
// Devices ranking, so a Device doesn't have a second row under the same address.
func testUsageNowNoMAC(t *testing.T, newEngine NewEngine) {
	at := t0.Add(2 * time.Minute)
	out := func(local string, mac flow.MAC, bytes uint64, domain string) flow.Flow {
		return withDomain(withMAC(instant(flow.DirectionOutbound, local, "198.51.100.1", 443, at, bytes), mac), domain)
	}
	s := load(t, newEngine,
		out("192.168.88.44", phoneMAC, 15_000_000, "www.example.com"),
		out("192.168.88.44", flow.MAC{}, 30_000_000, "www.example.com"),
		out("192.168.88.44", routerMAC, 7_500_000, ""),
		// Two Devices had this address, so its traffic without a MAC is neither's.
		out("192.168.88.50", laptopMAC, 6_000_000, ""),
		out("192.168.88.50", phoneMAC, 3_000_000, ""),
		out("192.168.88.50", flow.MAC{}, 1_500_000, ""),
	)
	res, err := s.UsageNow(ctx, t0, t0.Add(5*time.Minute), nil, 10, flowdata.Devices{Routers: []flow.MAC{routerMAC}})
	must(t, err)
	var got [][3]any
	for _, d := range res.Devices {
		got = append(got, [3]any{d.Host, d.MAC, d.OutBps})
	}
	eq(t, "devices", got, [][3]any{
		{"192.168.88.44", phoneMAC.String(), 1_480_000.0},
		{"192.168.88.50", laptopMAC.String(), 160_000.0},
		{"192.168.88.50", "", 40_000.0},
	})
	if len(res.Domains) != 1 || res.Domains[0].TopMAC != phoneMAC.String() {
		t.Errorf("domains %+v; want the phone as example.com's top user", res.Domains)
	}
}

func testDNSFlows(t *testing.T, newEngine NewEngine) {
	dns := func(dir flow.Direction, local string, mac flow.MAC, server string, port uint16, when time.Time) flow.Flow {
		return withMAC(instant(dir, local, server, port, when, 100), mac)
	}
	s := load(t, newEngine,
		dns(flow.DirectionInternal, "192.168.88.44", phoneMAC, "192.168.88.2", 53, t0),
		dns(flow.DirectionInternal, "192.168.88.44", phoneMAC, "192.168.88.2", 53, t0.Add(time.Second)),
		dns(flow.DirectionOutbound, "192.168.88.44", phoneMAC, "198.51.100.53", 53, t0),
		dns(flow.DirectionOutbound, "192.168.88.44", phoneMAC, "198.51.100.54", 853, t0),
		dns(flow.DirectionOutbound, "192.168.88.44", phoneMAC, "198.51.100.54", 443, t0), // HTTPS, not DNS this can tell
		dns(flow.DirectionOutbound, "192.168.88.46", privateMAC, "198.51.100.53", 53, t0),
		dns(flow.DirectionOutbound, "192.168.88.47", laptopMAC, "198.51.100.53", 443, t0),
		dns(flow.DirectionOutbound, "192.168.88.48", flow.MAC{}, "198.51.100.53", 53, t0), // no Device
		dns(flow.DirectionOutbound, "192.168.88.49", routerMAC, "198.51.100.53", 53, t0),  // a host behind a router hop
	)
	servers, err := s.DNSServers(ctx, flowdata.DNSServersQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), LocalHosts: []string{"192.168.88.44"}})
	must(t, err)
	var got [][3]any
	for _, d := range servers {
		got = append(got, [3]any{d.Server, d.Port, d.Flows})
	}
	// The busiest first: the Internal server with two Flows, then the others one each, by address.
	eq(t, "servers of .44", got, [][3]any{{"192.168.88.2", uint16(53), 2}, {"198.51.100.53", uint16(53), 1}, {"198.51.100.54", uint16(853), 1}})
	eq(t, "bytes and last", [2]any{servers[0].Bytes, servers[0].Last}, [2]any{uint64(200), t0.Add(time.Second)})
	other, err := s.DNSServers(ctx, flowdata.DNSServersQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), LocalHosts: []string{"192.168.88.45"}})
	must(t, err)
	eq(t, "another host's servers", len(other), 0)
	none, err := s.DNSServers(ctx, flowdata.DNSServersQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	must(t, err)
	eq(t, "no hosts asked", len(none), 0)

	// DNS Uses: per Device, address and server; a merged MAC is the Device it belongs to. A
	// host without a MAC, or with a router hop's, has no Device.
	uses, err := s.DNSUses(ctx, t0.Add(-time.Minute), t0.Add(time.Minute), flowdata.Devices{Routers: []flow.MAC{routerMAC}, Merged: map[flow.MAC]flow.MAC{privateMAC: phoneMAC}})
	must(t, err)
	type use struct {
		MAC    flow.MAC
		Host   string
		Server string
		Port   uint16
		Flows  int
	}
	var gotUses []use
	for _, u := range uses {
		gotUses = append(gotUses, use{u.MAC, u.Host.String(), u.Server.String(), u.Port, u.Flows})
	}
	slices.SortFunc(gotUses, func(a, b use) int {
		if c := slices.Compare(a.MAC[:], b.MAC[:]); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.Host, b.Host), cmp.Compare(a.Server, b.Server), cmp.Compare(a.Port, b.Port))
	})
	eq(t, "uses", gotUses, []use{
		{flow.MAC{}, "192.168.88.48", "198.51.100.53", 53, 1}, {flow.MAC{}, "192.168.88.49", "198.51.100.53", 53, 1},
		{phoneMAC, "192.168.88.44", "192.168.88.2", 53, 2}, {phoneMAC, "192.168.88.44", "198.51.100.53", 53, 1}, {phoneMAC, "192.168.88.44", "198.51.100.54", 853, 1},
		{phoneMAC, "192.168.88.46", "198.51.100.53", 53, 1},
	})
}

func testBusyMACs(t *testing.T, newEngine NewEngine) {
	// Busy is by the hours Flows were in: .44's phone at 11:30, the laptop at 13:10, a Flow with no MAC, an Internal one with a MAC.
	s := load(t, newEngine,
		withMAC(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0.Add(-30*time.Minute), 1), phoneMAC),
		withMAC(instant(flow.DirectionOutbound, "192.168.88.47", "198.51.100.1", 443, t0.Add(70*time.Minute), 1), laptopMAC),
		instant(flow.DirectionOutbound, "192.168.88.99", "198.51.100.1", 443, t0, 1),
	)
	busy := func(from, to time.Time) []string {
		t.Helper()
		macs, err := s.BusyMACs(ctx, from, to)
		must(t, err)
		slices.Sort(macs)
		return macs
	}
	phone, laptop := phoneMAC.String(), laptopMAC.String()
	eq(t, "the morning hours", busy(t0.Add(-2*time.Hour), t0), []string{phone})
	eq(t, "the afternoon", busy(t0, t0.Add(3*time.Hour)), []string{laptop})
	eq(t, "both", busy(t0.Add(-2*time.Hour), t0.Add(3*time.Hour)), []string{phone, laptop})
	eq(t, "a day without Flows", len(busy(t0.Add(48*time.Hour), t0.Add(72*time.Hour))), 0)
}

// A Host Label on a big prefix makes thousands of addresses one Local Host (rotating IPv6
// temporary addresses do). Every read that takes the list of addresses must cope.
func testHostMany(t *testing.T, newEngine NewEngine) {
	const n = 8000
	peer := "198.51.100.8"
	fs := make([]flow.Flow, n)
	for i := range fs {
		local := fmt.Sprintf("2001:db8:0:1:%x:%x:%x:%x", i*7919%65536, i*104729%65536, i%65536, i*31%65536)
		fs[i] = instant(flow.DirectionOutbound, local, peer, 443, t0.Add(-3*time.Hour+time.Duration(i)*time.Second), 100)
	}
	s := load(t, newEngine, fs...)
	group := prefix("2001:db8:0:1::/64")
	q := flowdata.HostQuery{Host: group, HostGroups: []netip.Prefix{group}, From: t0.Add(-6 * time.Hour), To: t0}
	addrs, err := s.HostAddresses(ctx, q)
	must(t, err)
	eq(t, "addresses", len(addrs), n)
	d, err := s.HostDetail(ctx, q)
	must(t, err)
	eq(t, "detail", [2]float64{d.SentBytes, d.Flows}, [2]float64{n * 100, n})
	eq(t, "detail addresses", len(d.Addresses), n)
	tr, err := s.HostTraffic(ctx, q)
	must(t, err)
	var sent float64
	for _, p := range tr.Points {
		sent += p.SentBps * tr.StepS / 8
	}
	if !near(sent, n*100) {
		t.Errorf("traffic adds up to %v bytes, want %d", sent, n*100)
	}
	top, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: q.From, To: q.To, Now: t0, LocalHosts: addrs})
	must(t, err)
	eq(t, "top Remote IPs", [2]any{len(top.Items), top.TotalBytes}, [2]any{1, float64(n * 100)})
	page, err := s.Flows(ctx, flowdata.FlowQuery{LocalHosts: addrs, From: q.From, To: q.To, Limit: 5})
	must(t, err)
	eq(t, "Flows", [2]int{len(page.Items), int(page.Total)}, [2]int{5, n})
}
