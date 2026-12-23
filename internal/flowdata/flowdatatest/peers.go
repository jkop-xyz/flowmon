package flowdatatest

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var peerCases = []testCase{
	{"HostPeersPerPeerAndService", testHostPeers},
	{"HostPeersOfADevice", testHostPeersDevice},
	{"HostPeersNeedRawFlowsOfADay", testHostPeersRange},
	{"HostPeersInsideAPrefixOrHostLabelCountBothEnds", testHostPeersInside},
	{"HostPeersIPv6AndICMP", testHostPeersIPv6ICMP},
	{"HostPeersSampledAndPartlyInTheWindow", testHostPeersShares},
	{"HostPeersOfOneExporter", testHostPeersExporter},
	{"FlowsRemoteFilterKeepsALocalPeerPairOfAHost", testFlowsLocalPeerPair},
}

// peerFlows are Flows around Local Host .5, all at 11:30:
//
//	P1 inbound  .5 ← 198.51.100.1 tcp 443 1000 AU (port 50000 here)
//	P2 outbound .5 → 198.51.100.1 tcp 443  100 AU
//	P3 outbound .5 → 198.51.100.1 tcp 53    30 AU
//	P4 outbound .5 → 198.51.100.2 tcp 40000  7 US (two high ports: the lower is the service)
//	P5 internal .5 → .20          tcp 445  400
//	P6 internal .21 → .5          tcp 445   70
//	P7 outbound .6 → 198.51.100.1 tcp 443    5 (another host)
func peerFlows() []flow.Flow {
	a := t0.Add(-30 * time.Minute)
	return []flow.Flow{
		withGeo(instant(flow.DirectionInbound, "192.168.88.5", "198.51.100.1", 443, a, 1000), "AU", 64496, "Org A"),
		withGeo(instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.1", 443, a, 100), "AU", 64496, "Org A"),
		withGeo(instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.1", 53, a, 30), "AU", 64496, "Org A"),
		withGeo(instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.2", 40000, a, 7), "US", 64497, "Org B"),
		instant(flow.DirectionInternal, "192.168.88.5", "192.168.88.20", 445, a, 400),
		instant(flow.DirectionInternal, "192.168.88.21", "192.168.88.5", 445, a, 70),
		instant(flow.DirectionOutbound, "192.168.88.6", "198.51.100.1", 443, a, 5),
	}
}

type peerKey struct {
	Peer string
	Kind flowdata.PeerKind
	Port uint16
}

func peerTable(items []flowdata.PeerRow) map[peerKey][3]any {
	got := map[peerKey][3]any{}
	for _, r := range items {
		got[peerKey{r.Peer, r.Kind, r.ServicePort}] = [3]any{r.ReceivedBytes, r.SentBytes, r.Country}
	}
	return got
}

// peerCounts is rows as received, sent and Flows per Peer and service.
func peerCounts(items []flowdata.PeerRow) map[peerKey][3]float64 {
	got := map[peerKey][3]float64{}
	for _, r := range items {
		got[peerKey{r.Peer, r.Kind, r.ServicePort}] = [3]float64{r.ReceivedBytes, r.SentBytes, r.Flows}
	}
	return got
}

// localTotals adds up received, sent and Flows over the Local Peer rows; rollupTotals does
// the same over HostDetail's Local Peers, which come from Rollups.
func localTotals(items []flowdata.PeerRow) [3]float64 {
	var out [3]float64
	for _, r := range items {
		if r.Kind == flowdata.PeerKindLocal {
			out[0], out[1], out[2] = out[0]+r.ReceivedBytes, out[1]+r.SentBytes, out[2]+r.Flows
		}
	}
	return out
}

func rollupTotals(peers []flowdata.HostItem) [3]float64 {
	var out [3]float64
	for _, p := range peers {
		out[0], out[1], out[2] = out[0]+p.ReceivedBytes, out[1]+p.SentBytes, out[2]+p.Flows
	}
	return out
}

// localPerPeer is the Local Peer rows per Peer, over every service, as HostDetail lists
// Local Peers without Host Labels.
func localPerPeer(items []flowdata.PeerRow) map[string][3]float64 {
	got := map[string][3]float64{}
	for _, r := range items {
		if r.Kind == flowdata.PeerKindLocal {
			g := got[r.Peer]
			got[r.Peer] = [3]float64{g[0] + r.ReceivedBytes, g[1] + r.SentBytes, g[2] + r.Flows}
		}
	}
	return got
}

func rollupPerPeer(peers []flowdata.HostItem) map[string][3]float64 {
	got := map[string][3]float64{}
	for _, p := range peers {
		got[p.Host] = [3]float64{p.ReceivedBytes, p.SentBytes, p.Flows}
	}
	return got
}

func testHostPeers(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, peerFlows()...)
	q := flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, LocalHosts: []string{"192.168.88.5"}}
	res, err := s.HostPeers(ctx, q)
	must(t, err)
	eq(t, "exact", [2]bool{res.Exact, res.Truncated}, [2]bool{true, false})
	// Busiest first. An Internal Flow the host received (P6) counts for its sender, as received.
	eq(t, "rows", peerTable(res.Items), map[peerKey][3]any{
		{"198.51.100.1", flowdata.PeerKindRemote, 443}:   {1000.0, 100.0, "AU"},
		{"198.51.100.1", flowdata.PeerKindRemote, 53}:    {0.0, 30.0, "AU"},
		{"198.51.100.2", flowdata.PeerKindRemote, 40000}: {0.0, 7.0, "US"},
		{"192.168.88.20", flowdata.PeerKindLocal, 445}:   {0.0, 400.0, ""},
		{"192.168.88.21", flowdata.PeerKindLocal, 445}:   {70.0, 0.0, ""},
	})
	eq(t, "order", []float64{res.Items[0].TotalBytes, res.Items[1].TotalBytes, res.Items[2].TotalBytes}, []float64{1100, 400, 70})
	eq(t, "protocol and Flows", [2]any{res.Items[0].Protocol, res.Items[0].Flows}, [2]any{uint8(6), 2.0})

	// The limit keeps the busiest rows and says there were more.
	q.Limit = 2
	cut, err := s.HostPeers(ctx, q)
	must(t, err)
	eq(t, "limited", [2]any{len(cut.Items), cut.Truncated}, [2]any{2, true})
	eq(t, "limited peers", []string{cut.Items[0].Peer, cut.Items[1].Peer}, []string{"198.51.100.1", "192.168.88.20"})

	// A host with no traffic, and no host at all, have no Peers, and still say the answer is exact.
	for name, hosts := range map[string][]string{"unknown": {"10.9.9.9"}, "none": {}, "nil": nil} {
		none, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, LocalHosts: hosts})
		must(t, err)
		eq(t, name, [2]any{len(none.Items), none.Exact}, [2]any{0, true})
	}
	// Several addresses make one subject: .6 as well as .5.
	both, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, LocalHosts: []string{"192.168.88.5", "192.168.88.6"}})
	must(t, err)
	eq(t, "two addresses", peerTable(both.Items)[peerKey{"198.51.100.1", flowdata.PeerKindRemote, 443}], [3]any{1000.0, 105.0, "AU"})
}

func testHostPeersDevice(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-30 * time.Minute)
	recv := withMAC(instant(flow.DirectionInternal, "192.168.88.20", "192.168.88.44", 22, a, 60), laptopMAC)
	recv.PeerMAC = phoneMAC
	s := load(t, newEngine,
		withMAC(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, a, 200), phoneMAC),
		withMAC(instant(flow.DirectionOutbound, "192.168.88.46", "198.51.100.1", 443, a, 50), privateMAC), // a merged MAC
		withMAC(instant(flow.DirectionInternal, "192.168.88.44", "192.168.88.20", 22, a, 10), phoneMAC),
		recv, // the phone is the Peer of this one
		withMAC(instant(flow.DirectionOutbound, "192.168.88.45", "198.51.100.1", 443, a, 999), laptopMAC),
	)
	q := flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, Device: traffic(t, s, phoneMAC, t0.Add(-time.Hour), t0, netip.Addr{})}
	res, err := s.HostPeers(ctx, q)
	must(t, err)
	eq(t, "rows", peerTable(res.Items), map[peerKey][3]any{
		{"198.51.100.1", flowdata.PeerKindRemote, 443}: {0.0, 250.0, ""},
		{"192.168.88.20", flowdata.PeerKindLocal, 22}:  {60.0, 10.0, ""},
	})
	alone, err := s.DeviceTraffic(ctx, flowdata.DeviceQuery{MAC: phoneMAC, From: q.From, To: q.To})
	must(t, err)
	q.Device = &alone
	res, err = s.HostPeers(ctx, q)
	must(t, err)
	eq(t, "without the merge", peerTable(res.Items)[peerKey{"198.51.100.1", flowdata.PeerKindRemote, 443}], [3]any{0.0, 200.0, ""})

	// The phone to its own merged MAC: both ends are the Device, so it sent and received it.
	// Only the sending row counts the Flow, as in Rollups.
	self := withMAC(instant(flow.DirectionInternal, "192.168.88.44", "192.168.88.46", 8080, a, 33), phoneMAC)
	self.PeerMAC = privateMAC
	s = load(t, newEngine, self, recv)
	q.Device = traffic(t, s, phoneMAC, q.From, q.To, netip.Addr{})
	res, err = s.HostPeers(ctx, q)
	must(t, err)
	eq(t, "inside the Device", peerCounts(res.Items), map[peerKey][3]float64{
		{"192.168.88.46", flowdata.PeerKindLocal, 8080}: {0, 33, 1},
		{"192.168.88.44", flowdata.PeerKindLocal, 8080}: {33, 0, 0},
		{"192.168.88.20", flowdata.PeerKindLocal, 22}:   {60, 0, 0},
	})
	d, err := s.HostDetail(ctx, flowdata.HostQuery{Device: q.Device, From: q.From, To: q.To})
	must(t, err)
	eq(t, "as Rollups count it", localPerPeer(res.Items), rollupPerPeer(d.LocalPeers))
}

// insideFlows are Flows of the prefix 192.168.88.20/31, all at 11:30:
//
//	I1 internal .20 → .21          tcp 445 400 (both ends inside)
//	I2 internal .21 → .5           tcp 22   70
//	I3 internal .5  → .20          tcp 80   30 (.20 received it)
//	I4 outbound .21 → 198.51.100.1 tcp 443   9
func insideFlows() []flow.Flow {
	a := t0.Add(-30 * time.Minute)
	return []flow.Flow{
		instant(flow.DirectionInternal, "192.168.88.20", "192.168.88.21", 445, a, 400),
		instant(flow.DirectionInternal, "192.168.88.21", "192.168.88.5", 22, a, 70),
		instant(flow.DirectionInternal, "192.168.88.5", "192.168.88.20", 80, a, 30),
		instant(flow.DirectionOutbound, "192.168.88.21", "198.51.100.1", 443, a, 9),
	}
}

// A Flow between two addresses of the subject is sent by one and received by the other, so it
// gives a row for each, as Rollups do; only the sender's counts the Flow.
func testHostPeersInside(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, insideFlows()...)
	peers := func(hq flowdata.HostQuery) (flowdata.PeersResult, flowdata.HostSummary) {
		t.Helper()
		addrs, err := s.HostAddresses(ctx, hq)
		must(t, err)
		res, err := s.HostPeers(ctx, flowdata.PeersQuery{From: hq.From, To: hq.To, LocalHosts: addrs})
		must(t, err)
		d, err := s.HostDetail(ctx, hq)
		must(t, err)
		return res, d
	}
	hq := flowdata.HostQuery{Host: prefix("192.168.88.20/31"), From: t0.Add(-time.Hour), To: t0}
	res, d := peers(hq)
	eq(t, "a prefix", peerCounts(res.Items), map[peerKey][3]float64{
		{"192.168.88.21", flowdata.PeerKindLocal, 445}: {0, 400, 1},
		{"192.168.88.20", flowdata.PeerKindLocal, 445}: {400, 0, 0},
		{"192.168.88.5", flowdata.PeerKindLocal, 22}:   {0, 70, 1},
		{"192.168.88.5", flowdata.PeerKindLocal, 80}:   {30, 0, 0},
		{"198.51.100.1", flowdata.PeerKindRemote, 443}: {0, 9, 1},
	})
	eq(t, "a prefix, as Rollups count it", localPerPeer(res.Items), rollupPerPeer(d.LocalPeers))

	// A Host Label's group leaves out .21, which has a label of its own: .21 is then a Peer.
	hq.Host, hq.HostGroups = prefix("192.168.88.16/28"), []netip.Prefix{prefix("192.168.88.16/28"), prefix("192.168.88.21")}
	res, d = peers(hq)
	eq(t, "a Host Label", peerCounts(res.Items), map[peerKey][3]float64{
		{"192.168.88.21", flowdata.PeerKindLocal, 445}: {0, 400, 1},
		{"192.168.88.5", flowdata.PeerKindLocal, 80}:   {30, 0, 0},
	})
	eq(t, "a Host Label, as Rollups count it", localTotals(res.Items), rollupTotals(d.LocalPeers))
}

func testHostPeersIPv6ICMP(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-30 * time.Minute)
	ping := withGeo(instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.9", 0, a, 84), "AU", 64496, "Org A")
	ping.Protocol, ping.LocalPort, ping.SrcPort = 1, 0, 0
	s := load(t, newEngine,
		withGeo(instant(flow.DirectionInbound, "2001:db8::5", "2001:db8:ffff::1", 443, a, 900), "DE", 64497, "Org B"),
		instant(flow.DirectionInternal, "2001:db8::5", "2001:db8::6", 22, a, 50),
		instant(flow.DirectionInternal, "2001:db8::7", "2001:db8::5", 22, a, 20),
		ping,
	)
	res, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, LocalHosts: []string{"2001:db8::5"}})
	must(t, err)
	eq(t, "IPv6", peerTable(res.Items), map[peerKey][3]any{
		{"2001:db8:ffff::1", flowdata.PeerKindRemote, 443}: {900.0, 0.0, "DE"},
		{"2001:db8::6", flowdata.PeerKindLocal, 22}:        {0.0, 50.0, ""},
		{"2001:db8::7", flowdata.PeerKindLocal, 22}:        {20.0, 0.0, ""},
	})
	// ICMP has no ports: its service is port 0 of protocol 1.
	res, err = s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, LocalHosts: []string{"192.168.88.5"}})
	must(t, err)
	if len(res.Items) != 1 {
		t.Fatalf("ICMP: %+v", res.Items)
	}
	r := res.Items[0]
	eq(t, "ICMP", [5]any{r.Peer, r.Protocol, r.ServicePort, r.SentBytes, r.Flows}, [5]any{"198.51.100.9", uint8(1), uint16(0), 84.0, 1.0})
}

// A Flow counts its share of bytes inside the window, spread over its duration, and is
// counted as a Flow where it ended. Sampled Flows' bytes are estimates.
func testHostPeersShares(t *testing.T, newEngine NewEngine) {
	sampled := instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.1", 443, t0.Add(-30*time.Minute), 1000)
	sampled.SamplingRate = 100
	recvSampled := instant(flow.DirectionInternal, "192.168.88.20", "192.168.88.5", 22, t0.Add(-30*time.Minute), 40)
	recvSampled.SamplingRate = 10
	s := load(t, newEngine,
		sampled,
		instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.1", 443, t0.Add(-20*time.Minute), 5),
		recvSampled,
		at(flow.DirectionOutbound, "192.168.88.5", "198.51.100.2", 80, t0.Add(-90*time.Minute), t0.Add(-30*time.Minute), 600), // half inside, ended inside
		at(flow.DirectionInbound, "192.168.88.5", "198.51.100.3", 80, t0.Add(-30*time.Minute), t0.Add(30*time.Minute), 400),   // half inside, ends after
		instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.4", 80, t0.Add(-2*time.Hour), 70),                         // before the window
	)
	res, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, LocalHosts: []string{"192.168.88.5"}})
	must(t, err)
	got := map[peerKey][4]float64{}
	for _, r := range res.Items {
		got[peerKey{r.Peer, r.Kind, r.ServicePort}] = [4]float64{r.ReceivedBytes, r.SentBytes, r.Flows, r.EstimatedBytes}
	}
	eq(t, "shares, Flows and estimates", got, map[peerKey][4]float64{
		{"198.51.100.1", flowdata.PeerKindRemote, 443}: {0, 1005, 2, 1000},
		{"192.168.88.20", flowdata.PeerKindLocal, 22}:  {40, 0, 0, 40},
		{"198.51.100.2", flowdata.PeerKindRemote, 80}:  {0, 300, 1, 0},
		{"198.51.100.3", flowdata.PeerKindRemote, 80}:  {200, 0, 0, 0},
	})
}

func testHostPeersExporter(t *testing.T, newEngine NewEngine) {
	other := instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.7", 443, t0.Add(-30*time.Minute), 77)
	other.Exporter = exporter2
	s := load(t, newEngine, append(peerFlows(), other)...)
	peers := func(e netip.Addr) []string {
		t.Helper()
		res, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, Exporter: e, LocalHosts: []string{"192.168.88.5"}})
		must(t, err)
		var out []string
		for _, r := range res.Items {
			out = append(out, r.Peer)
		}
		return out
	}
	eq(t, "the other Exporter", peers(exporter2), []string{"198.51.100.7"})
	eq(t, "the first", len(peers(exporter)), 5)
	eq(t, "both", len(peers(netip.Addr{})), 6)
}

func testHostPeersRange(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, peerFlows()...)
	peers := func(from, to time.Time) flowdata.PeersResult {
		t.Helper()
		res, err := s.HostPeers(ctx, flowdata.PeersQuery{From: from, To: to, LocalHosts: []string{"192.168.88.5"}})
		must(t, err)
		return res
	}
	reason := func(r flowdata.PeersResult) [3]any { return [3]any{r.Exact, r.Reason, len(r.Items)} }
	// Longer than a day: not answered here, and not claimed to be.
	eq(t, "25 hours", reason(peers(t0.Add(-25*time.Hour), t0)), [3]any{false, flowdata.ReasonRange, 0})
	// The first day after install: the last 24 hours start before the oldest raw day, but
	// there is nothing older to miss, so the answer is exact.
	eq(t, "day one", reason(peers(t0.Add(-24*time.Hour), t0)), [3]any{true, flowdata.ApproxReason(""), 5})
	eq(t, "before anything", reason(peers(t0.Add(-60*24*time.Hour), t0.Add(-59*24*time.Hour))), [3]any{true, flowdata.ApproxReason(""), 0})
	if _, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0, To: t0}); err == nil {
		t.Error("an empty range is accepted")
	}

	// Retention dropped the raw Flows of three days ago, and the Rollups still have them.
	old := t0.Add(-72 * time.Hour)
	must(t, s.Write(ctx, []flow.Flow{instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.1", 443, old, 10)}))
	_, err := s.DropDay(ctx, flowdata.TableFlows, old.Truncate(24*time.Hour))
	must(t, err)
	eq(t, "older than the raw Flows kept", reason(peers(t0.Add(-24*time.Hour), t0)), [3]any{false, flowdata.ReasonRetention, 0})
	eq(t, "inside the raw Flows kept", reason(peers(t0.Add(-time.Hour), t0)), [3]any{true, flowdata.ApproxReason(""), 5})
	eq(t, "too long is said first", reason(peers(t0.Add(-25*time.Hour), t0)), [3]any{false, flowdata.ReasonRange, 0})
}

// The Remote filter with a Local Host or Device is how the Flow Explorer shows one pair:
// it also keeps Internal Flows between them, in either direction.
func testFlowsLocalPeerPair(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-30 * time.Minute)
	pair := withMAC(instant(flow.DirectionInternal, "192.168.88.44", "192.168.88.20", 22, a, 10), phoneMAC)
	back := instant(flow.DirectionInternal, "192.168.88.20", "192.168.88.44", 22, a.Add(time.Second), 11)
	back.PeerMAC = phoneMAC
	s := load(t, newEngine, append(peerFlows(),
		pair, back,
		withMAC(instant(flow.DirectionInternal, "192.168.88.44", "192.168.88.30", 22, a, 12), phoneMAC), // another peer
	)...)
	list := func(q flowdata.FlowQuery) []uint64 {
		t.Helper()
		q.From, q.To, q.Sort, q.Asc = t0.Add(-time.Hour), t0, flowdata.SortBytes, true
		p, err := s.Flows(ctx, q)
		must(t, err)
		var out []uint64
		for _, f := range p.Items {
			out = append(out, f.Bytes)
		}
		return out
	}
	eq(t, "host and Local Peer, both ways", list(flowdata.FlowQuery{LocalHosts: []string{"192.168.88.44"}, Remote: addr("192.168.88.20")}), []uint64{10, 11})
	eq(t, "the Local Peer's side", list(flowdata.FlowQuery{LocalHosts: []string{"192.168.88.20"}, Remote: addr("192.168.88.44")}), []uint64{10, 11})
	eq(t, "device and Local Peer", list(flowdata.FlowQuery{Device: traffic(t, s, phoneMAC, t0.Add(-time.Hour), t0, netip.Addr{}), Remote: addr("192.168.88.20")}), []uint64{10, 11})
	eq(t, "a prefix of Local Peers", list(flowdata.FlowQuery{LocalHosts: []string{"192.168.88.44"}, RemoteNet: prefix("192.168.88.20/31")}), []uint64{10, 11})
	eq(t, "host, Remote IP: as before", list(flowdata.FlowQuery{LocalHosts: []string{"192.168.88.5"}, Remote: addr("198.51.100.1")}), []uint64{30, 100, 1000})
	// Alone, a Remote filter is still about Remote IPs.
	eq(t, "alone", len(list(flowdata.FlowQuery{Remote: addr("192.168.88.20")})), 0)
}
