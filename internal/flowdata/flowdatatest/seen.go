package flowdatatest

import (
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var seenCases = []testCase{
	{"ObserveAndRecordSeen", testSeen},
	{"ObserveSeenFollowsMergesAndSkipsRouters", testSeenMerges},
	{"UnseenOfCountsByDevice", testUnseenMerges},
	{"InboundPortsComeFromTheDevicesOwnPort", testSeenPorts},
	{"InboundPortsAtTheLimits", testSeenPortLimits},
	{"ObserveSeenFromDomainRollups", testSeenDomains},
	{"OldestRollup", testOldestRollup},
}

func seenSorted(obs []flowdata.Seen) []flowdata.Seen {
	out := slices.Clone(obs)
	slices.SortFunc(out, func(a, b flowdata.Seen) int {
		if c := compareStrings(a.MAC, b.MAC); c != 0 {
			return c
		}
		if c := compareStrings(string(a.Dimension), string(b.Dimension)); c != 0 {
			return c
		}
		return compareStrings(a.Value, b.Value)
	})
	return out
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func testSeen(t *testing.T, newEngine NewEngine) {
	mac := flow.MAC{0x02, 0, 0, 0, 0, 1}
	start := t0
	out := withMAC(withGeo(at(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, start, start.Add(20*time.Second), 1000), "DE", 64500, ""), mac)
	in := withMAC(withGeo(at(flow.DirectionInbound, "192.168.88.44", "198.51.100.2", 40000, start.Add(5*time.Minute), start.Add(5*time.Minute+10*time.Second), 500), "NL", 64501, ""), mac)
	in.LocalPort = 22
	s := load(t, newEngine, out, in)
	devs := flowdata.Devices{}

	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, start, start.Add(time.Hour), devs)
	must(t, err)
	m := mac.String()
	eq(t, "observed", seenSorted(obs), []flowdata.Seen{
		{MAC: m, Dimension: flowdata.SeenASN, Value: "64500", FirstSeen: start, LastSeen: start},
		{MAC: m, Dimension: flowdata.SeenASN, Value: "64501", FirstSeen: start.Add(5 * time.Minute), LastSeen: start.Add(5 * time.Minute)},
		{MAC: m, Dimension: flowdata.SeenCountry, Value: "DE", FirstSeen: start, LastSeen: start},
		{MAC: m, Dimension: flowdata.SeenCountry, Value: "NL", FirstSeen: start.Add(5 * time.Minute), LastSeen: start.Add(5 * time.Minute)},
	})
	// A range that ends before the second bucket doesn't see it.
	early, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, start, start.Add(5*time.Minute), devs)
	must(t, err)
	eq(t, "early range", len(early), 2)
	// By hours both are in the first hour.
	hours, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Hour, start, start.Add(time.Hour), devs)
	must(t, err)
	eq(t, "hour Rollups", len(hours), 4)

	unseen, known, err := s.UnseenOf(ctx, obs, start.Add(time.Hour), devs)
	must(t, err)
	eq(t, "before recording", [2]int{len(unseen), len(known)}, [2]int{len(obs), 0})
	must(t, s.RecordSeen(ctx, early))
	unseen, known, err = s.UnseenOf(ctx, obs, start.Add(time.Hour), devs)
	must(t, err)
	eq(t, "after recording", [2]any{len(unseen), known[m]}, [2]any{2, true})
	for _, u := range unseen {
		if u.Value != "64501" && u.Value != "NL" {
			t.Errorf("unseen %+v, want only what the early range didn't hold", u)
		}
	}

	// Recording again moves the last time on, never the first.
	later := flowdata.Seen{MAC: m, Dimension: flowdata.SeenASN, Value: "64500", FirstSeen: start.Add(time.Hour), LastSeen: start.Add(time.Hour)}
	must(t, s.RecordSeen(ctx, []flowdata.Seen{later}))
	earlier := flowdata.Seen{MAC: m, Dimension: flowdata.SeenASN, Value: "64500", FirstSeen: start.Add(-time.Hour), LastSeen: start.Add(-time.Hour)}
	must(t, s.RecordSeen(ctx, []flowdata.Seen{earlier}))
	rows, err := s.SeenOf(ctx, m, nil, 0)
	must(t, err)
	eq(t, "what the Device did", seenSorted(rows), []flowdata.Seen{
		{MAC: m, Dimension: flowdata.SeenASN, Value: "64500", FirstSeen: start.Add(-time.Hour), LastSeen: start.Add(time.Hour)},
		{MAC: m, Dimension: flowdata.SeenCountry, Value: "DE", FirstSeen: start, LastSeen: start},
	})
	limited, err := s.SeenOf(ctx, m, nil, 1)
	must(t, err)
	eq(t, "limit", len(limited), 1)
	// What a merged MAC did is the Device's.
	merged, err := s.SeenOf(ctx, "aa:bb:cc:00:00:01", []string{m}, 0)
	must(t, err)
	eq(t, "merged MACs", len(merged), 2)
	nobody, err := s.SeenOf(ctx, "aa:bb:cc:00:00:02", nil, 0)
	must(t, err)
	eq(t, "unknown MAC", len(nobody), 0)
}

func testSeenMerges(t *testing.T, newEngine NewEngine) {
	temp, known, router := flow.MAC{0x02, 0, 0, 0, 0, 9}, flow.MAC{0, 0x11, 0x22, 0, 0, 1}, flow.MAC{0, 0x11, 0x22, 0, 0, 2}
	f := withMAC(withGeo(at(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, t0.Add(time.Second), 10), "", 64500, ""), temp)
	r := withMAC(withGeo(at(flow.DirectionOutbound, "192.168.88.1", "198.51.100.1", 443, t0, t0.Add(time.Second), 10), "", 64501, ""), router)
	s := load(t, newEngine, f, r)
	devs := flowdata.Devices{Routers: []flow.MAC{router}, Merged: map[flow.MAC]flow.MAC{temp: known}}
	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, t0, t0.Add(time.Hour), devs)
	must(t, err)
	// The merged MAC is the known one, the router's traffic is nobody's, and no country is no observation of a country.
	eq(t, "observed", obs, []flowdata.Seen{{MAC: known.String(), Dimension: flowdata.SeenASN, Value: "64500", FirstSeen: t0, LastSeen: t0}})
}

// Rows are stored under the MAC they were seen with, and a Device is all of its MACs.
func testUnseenMerges(t *testing.T, newEngine NewEngine) {
	wired, wifi, other := flow.MAC{0, 0x11, 0x22, 0, 0, 1}, flow.MAC{0, 0x11, 0x22, 0, 0, 2}, flow.MAC{0, 0x11, 0x22, 0, 0, 3}
	seen := func(mac flow.MAC, asn string, at time.Time) flowdata.Seen {
		return flowdata.Seen{MAC: mac.String(), Dimension: flowdata.SeenASN, Value: asn, FirstSeen: at, LastSeen: at}
	}
	s := newEngine(t)
	must(t, s.RecordSeen(ctx, []flowdata.Seen{seen(wired, "64500", t0), seen(wifi, "64501", t0.Add(-48*time.Hour)), seen(other, "64503", t0)}))
	knownBy := t0.Add(-24 * time.Hour)
	later := t0.Add(time.Hour)
	obs := []flowdata.Seen{
		seen(wired, "64500", later), seen(wired, "64501", later), seen(wired, "64502", later.Add(time.Minute)),
		seen(wifi, "64500", later), seen(wifi, "64501", later), seen(wifi, "64502", later), seen(wifi, "64503", later),
		seen(other, "64500", later),
	}

	// Merged: what either MAC did is the Device's, and so is how long it is known.
	unseen, known, err := s.UnseenOf(ctx, obs, knownBy, flowdata.Devices{Merged: map[flow.MAC]flow.MAC{wifi: wired}})
	must(t, err)
	both := seen(wired, "64502", later)
	both.LastSeen = later.Add(time.Minute)
	eq(t, "merged", unseen, []flowdata.Seen{both, seen(wired, "64503", later), seen(other, "64500", later)})
	eq(t, "known when merged", known, map[string]bool{wired.String(): true})

	// Split: each has only its own.
	unseen, known, err = s.UnseenOf(ctx, obs, knownBy, flowdata.Devices{})
	must(t, err)
	eq(t, "split", unseen, []flowdata.Seen{
		seen(wired, "64501", later), seen(wired, "64502", later.Add(time.Minute)),
		seen(wifi, "64500", later), seen(wifi, "64502", later), seen(wifi, "64503", later), seen(other, "64500", later),
	})
	eq(t, "known when split", known, map[string]bool{wifi.String(): true})
}

func testSeenPorts(t *testing.T, newEngine NewEngine) {
	mac := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	mk := func(dir flow.Direction, localPort, peerPort uint16, when time.Time) flow.Flow {
		f := withMAC(at(dir, "192.168.88.44", "198.51.100.1", peerPort, when, when.Add(time.Second), 100), mac)
		f.LocalPort = localPort
		return f
	}
	s := load(t, newEngine,
		// Browsing: the Device's ephemeral port to the peer's 443, and the reply, both ways.
		mk(flow.DirectionOutbound, 50000, 443, t0), mk(flow.DirectionInbound, 50000, 443, t0),
		// Someone connects to its port 22, and it answers.
		mk(flow.DirectionInbound, 22, 40000, t0.Add(time.Minute)), mk(flow.DirectionOutbound, 22, 40000, t0.Add(time.Minute)),
		// A video call: ephemeral ports at both ends.
		mk(flow.DirectionInbound, 45000, 61000, t0.Add(2*time.Minute)),
	)
	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromFlows, flowdata.Minute, t0, t0.Add(time.Hour), flowdata.Devices{})
	must(t, err)
	eq(t, "from Flows", obs, []flowdata.Seen{{MAC: mac.String(), Dimension: flowdata.SeenInboundPort, Value: "22/tcp", FirstSeen: t0.Add(time.Minute), LastSeen: t0.Add(time.Minute)}})
	rollups, err := s.ObserveSeen(ctx, flowdata.SeenFromRollups, flowdata.Minute, t0, t0.Add(time.Hour), flowdata.Devices{})
	must(t, err)
	for _, o := range rollups {
		if o.Dimension == flowdata.SeenInboundPort {
			t.Errorf("Rollups gave %+v", o)
		}
	}
}

func testSeenPortLimits(t *testing.T, newEngine NewEngine) {
	mac := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	mk := func(proto uint8, port uint16, when time.Time) flow.Flow {
		f := withMAC(at(flow.DirectionInbound, "192.168.88.44", "198.51.100.1", 40000, when, when.Add(time.Second), 100), mac)
		f.Protocol, f.LocalPort = proto, port
		return f
	}
	s := load(t, newEngine, mk(17, 1, t0), mk(6, 1023, t0.Add(time.Minute)), mk(17, 1024, t0.Add(2*time.Minute)))
	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromFlows, flowdata.Minute, t0, t0.Add(time.Hour), flowdata.Devices{})
	must(t, err)
	var values []string
	for _, o := range seenSorted(obs) {
		values = append(values, o.Value)
	}
	// Each is the lower port of its Flow, so the service, at the bottom of the range and at the well-known limit.
	eq(t, "values", values, []string{"1/udp", "1023/tcp", "1024/udp"})
}

func testSeenDomains(t *testing.T, newEngine NewEngine) {
	mac := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	s := newEngine(t)
	_, err := s.BuildDomainRollups(ctx, t0)
	must(t, err)
	must(t, s.Write(ctx, []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.44", "www.bbc.co.uk", mac),
		domainFlow(flow.DirectionOutbound, t0.Add(2*time.Minute), 1000, "192.168.88.44", "", mac),
	}))
	_, err = s.BuildDomainRollups(ctx, t0.Add(10*time.Minute))
	must(t, err)
	obs, err := s.ObserveSeen(ctx, flowdata.SeenFromDomains, flowdata.Minute, t0.Add(-time.Hour), t0.Add(time.Hour), flowdata.Devices{})
	must(t, err)
	if len(obs) != 1 || obs[0].Dimension != flowdata.SeenDomain || obs[0].Value != "bbc.co.uk" || obs[0].MAC != mac.String() {
		t.Errorf("observed %+v", obs)
	}
}

func testOldestRollup(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	oldest, err := s.OldestRollup(ctx)
	must(t, err)
	if !oldest.IsZero() {
		t.Errorf("empty store: %v", oldest)
	}
	oct := time.Date(2026, 10, 31, 23, 40, 0, 0, time.UTC)
	must(t, s.Write(ctx, []flow.Flow{outbound(t0, t0, 1), outbound(oct, oct, 1)}))
	oldest, err = s.OldestRollup(ctx)
	must(t, err)
	sameTime(t, "oldest hour", oldest, time.Date(2026, 10, 31, 23, 0, 0, 0, time.UTC))
}
