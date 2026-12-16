package flowdatatest

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var peerCases = []testCase{
	{"HostPeersPerPeerAndService", testHostPeers},
	{"HostPeersOfADevice", testHostPeersDevice},
	{"HostPeersNeedRawFlowsOfADay", testHostPeersRange},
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
	q := flowdata.PeersQuery{From: t0.Add(-time.Hour), To: t0, Device: phoneMAC.String(), DeviceMACs: []string{privateMAC.String()}}
	res, err := s.HostPeers(ctx, q)
	must(t, err)
	eq(t, "rows", peerTable(res.Items), map[peerKey][3]any{
		{"198.51.100.1", flowdata.PeerKindRemote, 443}: {0.0, 250.0, ""},
		{"192.168.88.20", flowdata.PeerKindLocal, 22}:  {60.0, 10.0, ""},
	})
	q.DeviceMACs = nil
	res, err = s.HostPeers(ctx, q)
	must(t, err)
	eq(t, "without the merge", peerTable(res.Items)[peerKey{"198.51.100.1", flowdata.PeerKindRemote, 443}], [3]any{0.0, 200.0, ""})
}

func testHostPeersRange(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, peerFlows()...)
	// Longer than a day: not answered here, and not claimed to be.
	long, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-25 * time.Hour), To: t0, LocalHosts: []string{"192.168.88.5"}})
	must(t, err)
	eq(t, "25 hours", [2]any{long.Exact, len(long.Items)}, [2]any{false, 0})
	// Before the oldest raw Flows.
	old, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0.Add(-60 * 24 * time.Hour), To: t0.Add(-59 * 24 * time.Hour), LocalHosts: []string{"192.168.88.5"}})
	must(t, err)
	eq(t, "before the raw Flows", old.Exact, false)
	if _, err := s.HostPeers(ctx, flowdata.PeersQuery{From: t0, To: t0}); err == nil {
		t.Error("an empty range is accepted")
	}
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
	eq(t, "device and Local Peer", list(flowdata.FlowQuery{Device: phoneMAC.String(), Remote: addr("192.168.88.20")}), []uint64{10, 11})
	eq(t, "a prefix of Local Peers", list(flowdata.FlowQuery{LocalHosts: []string{"192.168.88.44"}, RemoteNet: prefix("192.168.88.20/31")}), []uint64{10, 11})
	eq(t, "host, Remote IP: as before", list(flowdata.FlowQuery{LocalHosts: []string{"192.168.88.5"}, Remote: addr("198.51.100.1")}), []uint64{30, 100, 1000})
	// Alone, a Remote filter is still about Remote IPs.
	eq(t, "alone", len(list(flowdata.FlowQuery{Remote: addr("192.168.88.20")})), 0)
}
