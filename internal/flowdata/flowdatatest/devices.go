package flowdatatest

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var deviceCases = []testCase{
	{"PagesCountWhatTheListCounts", testDevicePages},
	{"PageOfARouterHopOrMergedMAC", testDevicePageOfNoDevice},
	{"DNSServersOfADevice", testDeviceDNSServers},
	{"DeviceTrafficRangeErrors", testDeviceTrafficRange},
}

// traffic is which traffic counts as the Device mac's in [from, to), with deviceState.
func traffic(t *testing.T, s flowdata.Store, mac flow.MAC, from, to time.Time, exp netip.Addr) *flowdata.DeviceTraffic {
	t.Helper()
	d, err := s.DeviceTraffic(ctx, flowdata.DeviceQuery{MAC: mac, Devices: deviceState, From: from, To: to, Exporter: exp})
	must(t, err)
	return &d
}

// devicePageFlows are Flows of the phone (with its merged private MAC) and the laptop, the
// oldest at first and the rest at last. exporter2 never saw the laptop on .50.
func devicePageFlows(first, last time.Time) []flow.Flow {
	remote := func(dir flow.Direction, local string, mac flow.MAC, at time.Time, bytes uint64) flow.Flow {
		return withDomain(withMAC(instant(dir, local, "198.51.100.1", 443, at, bytes), mac), "www.example.com")
	}
	local := func(from string, fromMAC flow.MAC, to string, toMAC flow.MAC, bytes uint64) flow.Flow {
		f := withMAC(instant(flow.DirectionInternal, from, to, 445, last, bytes), fromMAC)
		f.PeerMAC = toMAC
		return f
	}
	second := func(f flow.Flow) flow.Flow { f.Exporter = exporter2; return f }
	none := flow.MAC{}
	return []flow.Flow{
		// .50 was the laptop's, then the phone's: traffic without a MAC there is nobody's.
		remote(flow.DirectionOutbound, "192.168.88.50", laptopMAC, first, 1),
		remote(flow.DirectionOutbound, "192.168.88.50", phoneMAC, last, 2),
		remote(flow.DirectionInbound, "192.168.88.50", none, last, 4),
		// .45 was the phone's only: traffic without a MAC there, or with a router hop's, is its own.
		remote(flow.DirectionOutbound, "192.168.88.45", phoneMAC, last, 8),
		remote(flow.DirectionInbound, "192.168.88.45", none, first, 16),
		remote(flow.DirectionInbound, "192.168.88.45", routerMAC, last, 32),
		remote(flow.DirectionOutbound, "192.168.88.46", privateMAC, last, 64),
		// Between the two, with and without the receiver's MAC and the sender's.
		remote(flow.DirectionOutbound, "192.168.88.47", laptopMAC, last, 128),
		local("192.168.88.45", phoneMAC, "192.168.88.47", laptopMAC, 256),
		local("192.168.88.47", laptopMAC, "192.168.88.45", none, 512),
		local("192.168.88.47", none, "192.168.88.46", privateMAC, 1024),
		local("192.168.88.50", none, "192.168.88.47", none, 2048),
		// Behind the router hop, and an address without a Device.
		remote(flow.DirectionOutbound, "192.168.88.1", routerMAC, last, 4096),
		remote(flow.DirectionOutbound, "192.168.88.99", none, last, 8192),
		// What the other Exporter saw of .50 is the phone's, with a MAC or without.
		second(remote(flow.DirectionOutbound, "192.168.88.50", phoneMAC, last, 1<<14)),
		second(remote(flow.DirectionInbound, "192.168.88.50", none, last, 1<<15)),
	}
}

// loadWithDomains is load with the Domain Rollups built: the Flows of each time are written,
// and then counted, before the later ones.
func loadWithDomains(t *testing.T, newEngine NewEngine, flows ...flow.Flow) flowdata.Store {
	t.Helper()
	s := newEngine(t)
	build := func(now time.Time) {
		t.Helper()
		_, err := s.BuildDomainRollups(ctx, now)
		must(t, err)
	}
	slices.SortStableFunc(flows, func(a, b flow.Flow) int { return a.Received.Compare(b.Received) })
	build(flows[0].Received) // the first build only marks where counting starts
	for len(flows) > 0 {
		at := flows[0].Received
		n := slices.IndexFunc(flows, func(f flow.Flow) bool { return f.Received.After(at) })
		if n < 0 {
			n = len(flows)
		}
		must(t, s.Write(ctx, flows[:n]))
		build(at.Add(flowdata.DomainRollupDelay + time.Minute))
		flows = flows[n:]
	}
	return s
}

func testDevicePages(t *testing.T, newEngine NewEngine) {
	const phoneAll = 2 + 8 + 16 + 32 + 64 + 256 + 512 + 1024 + 1<<14
	const laptopAll = 1 + 128 + 256 + 512 + 1024 + 2048
	for _, r := range []struct {
		name   string
		length time.Duration
		// lose drops the minute Rollups, so that hours stand in for them.
		lose   bool
		source flowdata.Source
	}{
		{"minutes", 2 * time.Hour, false, flowdata.SourceMinute},
		{"hours for lost minutes", 2 * time.Hour, true, flowdata.SourceHour},
		{"hours", 30 * time.Hour, false, flowdata.SourceHour},
		{"weeks", 40 * 24 * time.Hour, false, flowdata.SourceHour},
	} {
		t.Run(r.name, func(t *testing.T) {
			from, to := t0.Add(-r.length), t0
			s := loadWithDomains(t, newEngine, devicePageFlows(from.Add(10*time.Minute), t0.Add(-20*time.Minute))...)
			if r.lose {
				days, err := s.Days(ctx, flowdata.TableRollupMinute)
				must(t, err)
				for _, d := range days {
					_, err := s.DropDay(ctx, flowdata.TableRollupMinute, d)
					must(t, err)
				}
			}
			for _, c := range []struct {
				name          string
				exporter      netip.Addr
				phone, laptop float64
			}{
				{"every Exporter", netip.Addr{}, phoneAll, laptopAll},
				{"the first Exporter", exporter, phoneAll - 1<<14, laptopAll},
				{"the second Exporter", exporter2, 1<<14 + 1<<15, 0},
			} {
				list := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopDevices, From: from, To: to, Exporter: c.exporter, Limit: flowdata.MaxTopLimit, Devices: deviceState})
				eq(t, c.name+": source", list.Source, r.source)
				for mac, want := range map[flow.MAC]float64{phoneMAC: c.phone, laptopMAC: c.laptop} {
					var item flowdata.TopItem
					if i := slices.IndexFunc(list.Items, func(it flowdata.TopItem) bool { return it.Mac == mac.String() }); i >= 0 {
						item = list.Items[i]
					}
					what := c.name + ": " + mac.String()
					eq(t, what+": the list", item.TotalBytes, want)
					comparePage(t, s, what, item, traffic(t, s, mac, from, to, c.exporter), from, to, c.exporter)
				}
			}
		})
	}
}

// comparePage checks that every read of a Device's page counts what item, its row in the
// Devices list, says.
func comparePage(t *testing.T, s flowdata.Store, what string, item flowdata.TopItem, d *flowdata.DeviceTraffic, from, to time.Time, exp netip.Addr) {
	t.Helper()
	both := [2]float64{item.ReceivedBytes, item.SentBytes}
	q := flowdata.HostQuery{Device: d, From: from, To: to, Exporter: exp}
	sum, err := s.HostDetail(ctx, q)
	must(t, err)
	eq(t, what+": totals", [2]float64{sum.ReceivedBytes, sum.SentBytes}, both)
	eq(t, what+": addresses", len(sum.Addresses), len(d.Addresses))

	chart, err := s.HostTraffic(ctx, q)
	must(t, err)
	var got [2]float64
	for _, p := range chart.Points {
		got[0] += p.ReceivedBps * chart.StepS / 8
		got[1] += p.SentBps * chart.StepS / 8
	}
	if !near(got[0], both[0]) || !near(got[1], both[1]) {
		t.Errorf("%s: chart %v, want %v", what, got, both)
	}

	doms, err := s.TopDomains(ctx, flowdata.DomainQuery{From: from, To: to, Exporter: exp, Device: d})
	must(t, err)
	eq(t, what+": domains", doms.TotalBytes, sum.RemoteBytes)

	fq := flowdata.FlowQuery{From: from, To: to, Exporter: exp, Device: d, Limit: flowdata.MaxFlowList}
	page, err := s.Flows(ctx, fq)
	must(t, err)
	var flows float64
	for _, f := range page.Items {
		flows += float64(f.Bytes)
	}
	eq(t, what+": Flow Explorer", flows, item.TotalBytes)
	groups, err := s.FlowGroups(ctx, fq, flowdata.GroupExporter)
	must(t, err)
	flows = 0
	for _, g := range groups.Groups {
		flows += float64(g.Bytes)
	}
	eq(t, what+": Flow Explorer's groups", flows, item.TotalBytes)

	peers, err := s.HostPeers(ctx, flowdata.PeersQuery{From: from, To: to, Exporter: exp, Device: d})
	must(t, err)
	if !peers.Exact {
		return
	}
	got = [2]float64{}
	for _, p := range peers.Items {
		got[0] += p.ReceivedBytes
		got[1] += p.SentBytes
	}
	eq(t, what+": talked to", got, both)
}

// A router hop is no Device, and neither is a MAC merged into one. Their pages show the
// traffic that carries the MAC, and claim none without one.
func testDevicePageOfNoDevice(t *testing.T, newEngine NewEngine) {
	from, to := t0.Add(-time.Hour), t0
	s := loadWithDomains(t, newEngine, append(devicePageFlows(from, from),
		withMAC(instant(flow.DirectionOutbound, "192.168.88.1", "198.51.100.1", 443, from, 3), flow.MAC{}),
		withMAC(instant(flow.DirectionOutbound, "192.168.88.46", "198.51.100.1", 443, from, 5), flow.MAC{}))...)

	router := traffic(t, s, routerMAC, from, to, netip.Addr{})
	eq(t, "the router's traffic", *router, flowdata.DeviceTraffic{
		MACs: []string{routerMAC.String()}, Addresses: []string{"192.168.88.1", "192.168.88.45"},
		Shared: []flowdata.SharedAddress{{Address: "192.168.88.45", Devices: []string{phoneMAC.String()}}},
	})
	private := traffic(t, s, privateMAC, from, to, netip.Addr{})
	eq(t, "the merged MAC's traffic", *private, flowdata.DeviceTraffic{
		MACs: []string{privateMAC.String()}, NoMAC: []string{routerMAC.String()}, Addresses: []string{"192.168.88.46"},
	})
	phone := traffic(t, s, phoneMAC, from, to, netip.Addr{})
	eq(t, "the phone's traffic", *phone, flowdata.DeviceTraffic{
		MACs: []string{phoneMAC.String(), privateMAC.String()}, NoMAC: []string{routerMAC.String()},
		Addresses: []string{"192.168.88.45", "192.168.88.46", "192.168.88.50"}, Sole: []string{"192.168.88.45", "192.168.88.46"},
		Shared: []flowdata.SharedAddress{{Address: "192.168.88.50", Devices: []string{laptopMAC.String()}}},
	})
	for _, c := range []struct {
		name   string
		device *flowdata.DeviceTraffic
		rx, tx float64
	}{{"router", router, 32, 4096}, {"merged MAC", private, 1024, 64}} {
		comparePage(t, s, c.name, flowdata.TopItem{ReceivedBytes: c.rx, SentBytes: c.tx, TotalBytes: c.rx + c.tx}, c.device, from, to, netip.Addr{})
	}

	// A MAC with no traffic has a page too, and it is empty.
	unknown := traffic(t, s, flow.MAC{0x3c, 0, 0, 0, 0, 1}, from, to, netip.Addr{})
	if unknown.Addresses == nil {
		t.Error("the addresses of an unknown MAC are nil, which callers read as no filter")
	}
	comparePage(t, s, "unknown MAC", flowdata.TopItem{}, unknown, from, to, netip.Addr{})
}

func testDeviceDNSServers(t *testing.T, newEngine NewEngine) {
	from, to := t0.Add(-time.Hour), t0
	dns := func(local string, mac flow.MAC, server string) flow.Flow {
		return withMAC(instant(flow.DirectionOutbound, local, server, 53, from, 100), mac)
	}
	s := load(t, newEngine,
		dns("192.168.88.50", laptopMAC, "198.51.100.51"),
		dns("192.168.88.50", phoneMAC, "198.51.100.52"),
		dns("192.168.88.50", flow.MAC{}, "198.51.100.53"),
		dns("192.168.88.45", phoneMAC, "198.51.100.54"),
		dns("192.168.88.45", flow.MAC{}, "198.51.100.55"),
	)
	device := traffic(t, s, phoneMAC, from, to, netip.Addr{})
	servers := func(q flowdata.DNSServersQuery) []string {
		t.Helper()
		q.From, q.To = from, to
		found, err := s.DNSServers(ctx, q)
		must(t, err)
		var out []string
		for _, d := range found {
			out = append(out, d.Server)
		}
		return out
	}
	eq(t, "servers", servers(flowdata.DNSServersQuery{Device: device}), []string{"198.51.100.52", "198.51.100.54", "198.51.100.55"})
	eq(t, "servers, one address left out", servers(flowdata.DNSServersQuery{Device: device, Except: []string{"192.168.88.45"}}), []string{"198.51.100.52"})
	eq(t, "servers of an address, another left out", servers(flowdata.DNSServersQuery{LocalHosts: []string{"192.168.88.45", "192.168.88.50"},
		Except: []string{"192.168.88.50"}}), []string{"198.51.100.54", "198.51.100.55"})
}

func testDeviceTrafficRange(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	for name, r := range map[string][2]time.Time{"empty": {t0, t0}, "too long": {t0, t0.Add(800 * 24 * time.Hour)}} {
		if _, err := s.DeviceTraffic(ctx, flowdata.DeviceQuery{MAC: phoneMAC, From: r[0], To: r[1]}); err != flowdata.ErrInvalidRange {
			t.Errorf("%s: %v", name, err)
		}
	}
	none := traffic(t, s, phoneMAC, t0.Add(-time.Hour), t0, netip.Addr{})
	eq(t, "an empty store", [2]int{len(none.Addresses), len(none.MACs)}, [2]int{0, 2})
}
