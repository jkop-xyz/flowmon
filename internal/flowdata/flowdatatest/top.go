package flowdatatest

import (
	"errors"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var topCases = []testCase{
	{"TopDimensions", testTopDimensions},
	{"TopInternetLeavesOutInternalTraffic", testTopInternet},
	{"TopTiesAreOrderedByTheirValue", testTopTies},
	{"TopGroupsHostsByHostLabelPrefix", testTopHostGroups},
	{"TopDevices", testTopDevices},
	{"TopRangesLimitsAndErrors", testTopRanges},
	{"TopAcrossMidnightAndZones", testTopMidnight},
	{"TopCountsEstimatesOfSampledFlows", testTopSampled},
	{"TopExporterFilter", testTopExporter},
	{"ASNOwnerNamesFollowTheLatestFlow", testASNNames},
	{"MinuteTraffic", testMinuteTraffic},
	{"UsageNow", testUsageNow},
	{"UsageNowGroupsMACLessTrafficByPrefix", testUsageNowGroups},
	{"UsageNowCountsMACLessTrafficForItsDevice", testUsageNowNoMAC},
}

var from, to = t0.Add(-time.Hour), t0

// topFlows is the data of the Top cases, all in the minute starting 11:30 (an instant
// Flow is in the minute it ended):
//
//	T1 outbound  .44 → 198.51.100.1  tcp 443  1000  US AS64496 "Org A"
//	T2 inbound   .44 ← 198.51.100.2  udp 53   4000  DE AS64497 "Org B"
//	T3 inbound   .50 ← 198.51.100.2  udp 53   9000  DE AS64497 "Org B"
//	T4 internal  .44 → .20           tcp 22    500
//	T5 outbound  .50 → 203.0.113.9   tcp 443   100  no GeoIP data
func topFlows() []flow.Flow {
	a := t0.Add(-30 * time.Minute)
	t4 := instant(flow.DirectionInternal, "192.168.88.44", "192.168.88.20", 22, a, 500)
	t2 := withGeo(instant(flow.DirectionInbound, "192.168.88.44", "198.51.100.2", 53, a, 4000), "DE", 64497, "Org B")
	t2.Protocol = 17
	t3 := withGeo(instant(flow.DirectionInbound, "192.168.88.50", "198.51.100.2", 53, a, 9000), "DE", 64497, "Org B")
	t3.Protocol = 17
	return []flow.Flow{
		withGeo(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, a, 1000), "US", 64496, "Org A"),
		t2, t3, t4,
		instant(flow.DirectionOutbound, "192.168.88.50", "203.0.113.9", 443, a, 100),
	}
}

func top(t *testing.T, s flowdata.Store, q flowdata.TopQuery) flowdata.TopResult {
	t.Helper()
	if q.From.IsZero() {
		q.From, q.To = from, to
	}
	res, err := s.Top(ctx, q)
	must(t, err)
	return res
}

func testTopDimensions(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, topFlows()...)

	// Local Hosts: their own traffic, both sides of Internal traffic. .44 received 4000 and
	// sent 1000 + 500; .50 received 9000 and sent 100; .20 received 500 from .44.
	hosts := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts})
	eq(t, "hosts", hostNames(hosts.Items), []string{"192.168.88.50", "192.168.88.44", "192.168.88.20"})
	eq(t, "host totals", totals(hosts.Items), []float64{9100, 5500, 500})
	eq(t, ".44 received", hosts.Items[1].ReceivedBytes, 4000.0)
	eq(t, ".44 sent", hosts.Items[1].SentBytes, 1500.0)
	eq(t, ".20 received", hosts.Items[2].ReceivedBytes, 500.0)
	eq(t, "hosts total, count and source", [3]any{hosts.TotalBytes, hosts.Count, hosts.Source}, [3]any{15100.0, 3, flowdata.SourceMinute})
	sameTime(t, "from", hosts.From, from)
	sameTime(t, "to", hosts.To, to)
	if hosts.Items[0].Mac != "" || hosts.Items[0].Addresses != 0 || hosts.Approximate {
		t.Errorf("host item %+v", hosts.Items[0])
	}

	// A limit shortens the list, not the total or the count.
	one := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, Limit: 1})
	eq(t, "limit 1", hostNames(one.Items), []string{"192.168.88.50"})
	eq(t, "limit 1 total and count", [2]any{one.TotalBytes, one.Count}, [2]any{15100.0, 3})

	// Protocols are Network Totals: received from and sent to Remote IPs, Internal counted once.
	protos := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopProtocols})
	eq(t, "protocols", [][3]float64{
		{float64(protos.Items[0].Protocol), protos.Items[0].ReceivedBytes, protos.Items[0].TotalBytes},
		{float64(protos.Items[1].Protocol), protos.Items[1].SentBytes, protos.Items[1].TotalBytes},
	}, [][3]float64{{17, 13000, 13000}, {6, 1100, 1600}})
	eq(t, "tcp internal", protos.Items[1].InternalBytes, 500.0)
	eq(t, "protocol total", [2]any{len(protos.Items), protos.TotalBytes}, [2]any{2, 14600.0})

	ports := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopServicePorts})
	var got [][3]float64
	for _, it := range ports.Items {
		got = append(got, [3]float64{float64(it.Protocol), float64(it.ServicePort), it.TotalBytes})
	}
	eq(t, "service ports (protocol, port, bytes)", got, [][3]float64{{17, 53, 13000}, {6, 443, 1100}, {6, 22, 500}})
	eq(t, "ports total", ports.TotalBytes, 14600.0)

	// Countries and ASN Owners are of Remote IPs only; traffic without GeoIP data is one row.
	countries := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopCountries})
	var cs []string
	for _, it := range countries.Items {
		cs = append(cs, fmt.Sprintf("%q %v %v", it.Country, it.ReceivedBytes, it.SentBytes))
	}
	eq(t, "countries", cs, []string{`"DE" 13000 0`, `"US" 0 1000`, `"" 0 100`})
	eq(t, "countries total and count", [2]any{countries.TotalBytes, countries.Count}, [2]any{14100.0, 3})

	asns := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopASNs})
	var as []string
	for _, it := range asns.Items {
		as = append(as, fmt.Sprintf("%d %q", it.ASN, it.ASNOrg))
	}
	eq(t, "ASN Owners", as, []string{`64497 "Org B"`, `64496 "Org A"`, `0 ""`})

	if _, err := s.Top(ctx, flowdata.TopQuery{Dimension: "colours", From: from, To: to}); !errors.Is(err, flowdata.ErrUnknownDimension) {
		t.Errorf("unknown dimension: %v", err)
	}

	// Compaction merges rows and changes no answer.
	must(t, s.Compact(ctx))
	eq(t, "hosts after Compact", top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts}), hosts)
	eq(t, "ports after Compact", top(t, s, flowdata.TopQuery{Dimension: flowdata.TopServicePorts}), ports)
}

func testTopInternet(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, topFlows()...)
	// Without the Internal Flow .44 has 4000 + 1000 and .50 has 9100; .20 has nothing.
	hosts := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, Internet: true})
	eq(t, "hosts", hostNames(hosts.Items), []string{"192.168.88.50", "192.168.88.44"})
	eq(t, "totals", [3]any{totals(hosts.Items)[1], hosts.TotalBytes, hosts.Count}, [3]any{5000.0, 14100.0, 2})
	devices := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopDevices, Internet: true})
	eq(t, "devices (no MACs: by address)", hostNames(devices.Items), []string{"192.168.88.50", "192.168.88.44"})
	for _, dim := range []flowdata.TopDimension{flowdata.TopProtocols, flowdata.TopServicePorts} {
		res := top(t, s, flowdata.TopQuery{Dimension: dim, Internet: true})
		eq(t, string(dim)+" total", res.TotalBytes, 14100.0)
		for _, it := range res.Items {
			if it.ServicePort == 22 || it.InternalBytes != 0 {
				t.Errorf("%s lists Internal traffic: %+v", dim, it)
			}
		}
	}
}

// Equal totals are ranked by the value ranked, smallest first, so a list and the choice a
// limit makes among equals are the same on every engine and every run.
func testTopTies(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-30 * time.Minute)
	var fs []flow.Flow
	// Hosts .10, .15 and .20 have 100 bytes, .30 has 50, with different peers, protocols, ports and countries.
	for i, h := range []struct {
		host, peer, country string
		proto               uint8
		port                uint16
		asn                 uint32
		bytes               uint64
	}{
		{"192.168.88.30", "198.51.100.1", "AU", 1, 0, 64501, 50},
		{"192.168.88.20", "198.51.100.2", "US", 17, 443, 64503, 100},
		{"192.168.88.10", "198.51.100.3", "DE", 6, 80, 64502, 100},
		{"192.168.88.15", "198.51.100.4", "BR", 6, 443, 64500, 100},
	} {
		f := withGeo(instant(flow.DirectionOutbound, h.host, h.peer, h.port, a, h.bytes), h.country, h.asn, fmt.Sprint("Org ", i))
		f.Protocol = h.proto
		if h.proto == 1 {
			f.LocalPort = 0 // ICMP has no ports
		}
		fs = append(fs, f)
	}
	s := load(t, newEngine, fs...)
	for _, c := range []struct {
		dim   flowdata.TopDimension
		limit int
		want  []string
	}{
		{flowdata.TopLocalHosts, 0, []string{"192.168.88.10", "192.168.88.15", "192.168.88.20", "192.168.88.30"}},
		{flowdata.TopLocalHosts, 2, []string{"192.168.88.10", "192.168.88.15"}},
		{flowdata.TopCountries, 0, []string{"BR", "DE", "US", "AU"}},
		{flowdata.TopCountries, 2, []string{"BR", "DE"}},
		{flowdata.TopASNs, 0, []string{"64500", "64502", "64503", "64501"}},
		{flowdata.TopASNs, 2, []string{"64500", "64502"}},
		{flowdata.TopProtocols, 0, []string{"6", "17", "1"}}, // tcp has 200, udp 100 and icmp 50: no ties, a check on the order itself
		{flowdata.TopServicePorts, 0, []string{"6/80", "6/443", "17/443", "1/0"}},
		{flowdata.TopServicePorts, 2, []string{"6/80", "6/443"}},
	} {
		res := top(t, s, flowdata.TopQuery{Dimension: c.dim, Limit: c.limit})
		var got []string
		for _, it := range res.Items {
			switch c.dim {
			case flowdata.TopLocalHosts:
				got = append(got, it.Host)
			case flowdata.TopCountries:
				got = append(got, it.Country)
			case flowdata.TopASNs:
				got = append(got, fmt.Sprint(it.ASN))
			case flowdata.TopProtocols:
				got = append(got, fmt.Sprint(it.Protocol))
			default:
				got = append(got, fmt.Sprintf("%d/%d", it.Protocol, it.ServicePort))
			}
		}
		eq(t, fmt.Sprintf("%s limit %d", c.dim, c.limit), got, c.want)
	}
}

func testTopHostGroups(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-30 * time.Minute)
	const peer = "198.51.100.1"
	s := load(t, newEngine,
		instant(flow.DirectionOutbound, "2001:db8::a", peer, 443, a, 100),
		instant(flow.DirectionInbound, "2001:db8::b", peer, 443, a, 250),
		instant(flow.DirectionOutbound, "192.168.88.5", peer, 443, a, 300),
		instant(flow.DirectionOutbound, "192.168.88.6", peer, 443, a, 10),
		// Labelled on its own inside the /64: not part of the group.
		instant(flow.DirectionOutbound, "2001:db8::c", peer, 443, a, 1),
	)
	// An address counts towards the longest group that contains it, unless that is the address alone.
	groups := []netip.Prefix{prefix("2001:db8::/64"), prefix("2001:db8::/32"), prefix("2001:db8::c")}
	res := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, Limit: 2, HostGroups: groups})
	eq(t, "hosts", hostNames(res.Items), []string{"2001:db8::/64", "192.168.88.5"})
	g := res.Items[0]
	eq(t, "the group", [4]float64{float64(g.Addresses), g.SentBytes, g.ReceivedBytes, g.TotalBytes}, [4]float64{2, 100, 250, 350})
	eq(t, "the address", [2]float64{float64(res.Items[1].Addresses), res.Items[1].TotalBytes}, [2]float64{0, 300})
	// The group counts once: the group, .5, .6 and ::c.
	eq(t, "total and count", [2]any{res.TotalBytes, res.Count}, [2]any{661.0, 4})
	// The same Local Hosts as Devices without MACs.
	dev := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopDevices, Limit: 2, HostGroups: groups})
	eq(t, "devices by group", hostNames(dev.Items), []string{"2001:db8::/64", "192.168.88.5"})
}

// deviceFlows are Flows of three Devices and addresses without one, one minute apart.
//
//	11:30 phone    .44 out 1000 to AU-less 198.51.100.1  (US AS64496)
//	11:31 phone    .45 in  4000 from 198.51.100.2        (DE AS64497)
//	11:32 private  .46 out  500 (a MAC merged into the phone)   (US AS64496)
//	11:30 laptop   .47 out 3000                           (DE AS64497)
//	11:30 router   .1  out  700 (a router hop: counts as no MAC)
//	11:30 no MAC   .44 out  200 (the phone's address, seen with no MAC)   (US AS64496)
//	11:30 no MAC   .99 out  100
func deviceFlows() []flow.Flow {
	a := t0.Add(-30 * time.Minute)
	us := func(f flow.Flow) flow.Flow { return withGeo(f, "US", 64496, "Org A") }
	de := func(f flow.Flow) flow.Flow { return withGeo(f, "DE", 64497, "Org B") }
	return []flow.Flow{
		us(withMAC(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, a, 1000), phoneMAC)),
		de(withMAC(instant(flow.DirectionInbound, "192.168.88.45", "198.51.100.2", 443, a.Add(time.Minute), 4000), phoneMAC)),
		us(withMAC(instant(flow.DirectionOutbound, "192.168.88.46", "198.51.100.1", 443, a.Add(2*time.Minute), 500), privateMAC)),
		de(withMAC(instant(flow.DirectionOutbound, "192.168.88.47", "198.51.100.2", 443, a, 3000), laptopMAC)),
		withMAC(instant(flow.DirectionOutbound, "192.168.88.1", "198.51.100.1", 443, a, 700), routerMAC),
		us(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, a, 200)),
		instant(flow.DirectionOutbound, "192.168.88.99", "198.51.100.1", 443, a, 100),
	}
}

var deviceState = flowdata.Devices{
	Routers: []flow.MAC{routerMAC},
	Merged:  map[flow.MAC]flow.MAC{privateMAC: phoneMAC},
}

func testTopDevices(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, deviceFlows()...)
	res := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopDevices, Devices: deviceState})
	var rows []string
	for _, it := range res.Items {
		rows = append(rows, fmt.Sprintf("%s|%s|rx %v|tx %v|addresses %d", it.Mac, it.Host, it.ReceivedBytes, it.SentBytes, it.Addresses))
	}
	// The phone is three addresses and a merged MAC, and takes the MAC-less traffic of the
	// one address ( .44) that only it used; the router's traffic and .99's count by address.
	eq(t, "devices", rows, []string{
		"3c:5a:b4:00:00:01|192.168.88.46|rx 4000|tx 1700|addresses 3",
		"3c:5a:b4:00:00:02|192.168.88.47|rx 0|tx 3000|addresses 0",
		"|192.168.88.1|rx 0|tx 700|addresses 0",
		"|192.168.88.99|rx 0|tx 100|addresses 0",
	})
	eq(t, "total and count", [2]any{res.TotalBytes, res.Count}, [2]any{9500.0, 4})
	if res.Items[0].LastSeen == nil || !res.Items[0].LastSeen.Equal(t0.Add(-28*time.Minute)) {
		t.Errorf("phone last seen %v, want 11:32, the minute it last had traffic", res.Items[0].LastSeen)
	}
	// Without the state a MAC stays itself and a router's traffic is its own.
	plain := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopDevices})
	// Five: the phone (with .44's MAC-less traffic), the private MAC, the laptop, the router and .99.
	eq(t, "without Devices", len(plain.Items), 5)
}

func testTopRanges(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-30 * time.Minute)
	var fs []flow.Flow
	for i := range 12 {
		fs = append(fs, instant(flow.DirectionOutbound, fmt.Sprintf("192.168.88.%d", 100+i), "198.51.100.1", 443, a, uint64(1000+i)))
	}
	s := load(t, newEngine, fs...)
	// No limit means ten; every host has traffic and Count says 12.
	res := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts})
	eq(t, "default limit", [2]int{len(res.Items), res.Count}, [2]int{10, 12})
	eq(t, "the busiest first", res.Items[0].Host, "192.168.88.111")
	// Under a day comes from minute Rollups, a day or more from hour Rollups.
	for _, c := range []struct {
		rng  time.Duration
		want flowdata.Source
	}{{time.Hour, flowdata.SourceMinute}, {24*time.Hour - time.Minute, flowdata.SourceMinute}, {24 * time.Hour, flowdata.SourceHour}, {48 * time.Hour, flowdata.SourceHour}} {
		r := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: t0.Add(-c.rng), To: t0})
		if r.Source != c.want || r.TotalBytes != 12066 {
			t.Errorf("%v: source %s total %v, want %s and 12066", c.rng, r.Source, r.TotalBytes, c.want)
		}
	}
	for name, q := range map[string]flowdata.TopQuery{
		"empty":     {Dimension: flowdata.TopLocalHosts, From: t0, To: t0},
		"backwards": {Dimension: flowdata.TopLocalHosts, From: t0, To: t0.Add(-time.Hour)},
		"too long":  {Dimension: flowdata.TopLocalHosts, From: t0, To: t0.Add(800 * 24 * time.Hour)},
	} {
		if _, err := s.Top(ctx, q); !errors.Is(err, flowdata.ErrInvalidRange) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An empty store answers an empty list.
	empty := top(t, newEngine(t), flowdata.TopQuery{Dimension: flowdata.TopCountries})
	if len(empty.Items) != 0 || empty.Items == nil || empty.TotalBytes != 0 || empty.Count != 0 {
		t.Errorf("empty store: %+v", empty)
	}
}

func testTopMidnight(t *testing.T, newEngine NewEngine) {
	// 23:59 to 00:01 over two UTC days, 1,200,000 bytes: 600,000 in each minute table.
	s := load(t, newEngine, outbound(midnight.Add(-time.Minute), midnight.Add(time.Minute), 1_200_000))
	for name, c := range map[string]struct {
		from, to time.Time
		want     float64
	}{
		"before":           {midnight.Add(-time.Hour), midnight, 600_000},
		"after":            {midnight, midnight.Add(time.Hour), 600_000},
		"across":           {midnight.Add(-time.Hour), midnight.Add(time.Hour), 1_200_000},
		"a day by hours":   {midnight.Add(-12 * time.Hour), midnight.Add(12 * time.Hour), 1_200_000},
		"just the minute":  {midnight.Add(-time.Minute), midnight, 600_000},
		"a minute after":   {midnight.Add(time.Minute), midnight.Add(2 * time.Minute), 0},
		"before the start": {midnight.Add(-2 * time.Minute), midnight.Add(-time.Minute), 0},
	} {
		if got := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: c.from, To: c.to}).TotalBytes; !near(got, c.want) {
			t.Errorf("%s: %v bytes, want %v", name, got, c.want)
		}
	}
	// A range written in another zone is the same range.
	zone := time.FixedZone("UTC+14", 14*3600)
	zoned := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: midnight.Add(-time.Hour).In(zone), To: midnight.In(zone)})
	if !near(zoned.TotalBytes, 600_000) || !zoned.To.Equal(midnight) {
		t.Errorf("in UTC+14: %+v", zoned)
	}
}

func testTopSampled(t *testing.T, newEngine NewEngine) {
	sampled := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 100_000)
	sampled.SamplingRate = 100 // an estimate, scaled up at ingest
	s := load(t, newEngine, sampled, instant(flow.DirectionInbound, "192.168.88.44", "198.51.100.1", 443, t0, 500))
	for _, dim := range []flowdata.TopDimension{flowdata.TopLocalHosts, flowdata.TopProtocols, flowdata.TopServicePorts, flowdata.TopDevices} {
		res := top(t, s, flowdata.TopQuery{Dimension: dim, From: t0.Add(-30 * time.Minute), To: t0.Add(30 * time.Minute)})
		if res.EstimatedBytes != 100_000 || res.TotalBytes != 100_500 || res.Items[0].EstimatedBytes != 100_000 {
			t.Errorf("%s: estimated %v of %v (item %v), want 100000 of 100500", dim, res.EstimatedBytes, res.TotalBytes, res.Items[0].EstimatedBytes)
		}
	}
	must(t, s.Compact(ctx))
	if res := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: t0.Add(-30 * time.Minute), To: t0.Add(30 * time.Minute)}); res.EstimatedBytes != 100_000 {
		t.Errorf("after Compact: %v", res.EstimatedBytes)
	}
}

func testTopExporter(t *testing.T, newEngine NewEngine) {
	other := instant(flow.DirectionOutbound, "192.168.88.60", "198.51.100.9", 443, t0.Add(-time.Minute), 777)
	other.Exporter = exporter2
	s := load(t, newEngine, append(topFlows(), other)...)
	for _, dim := range []flowdata.TopDimension{flowdata.TopLocalHosts, flowdata.TopProtocols, flowdata.TopCountries, flowdata.TopDevices} {
		two := top(t, s, flowdata.TopQuery{Dimension: dim, Exporter: exporter2})
		eq(t, string(dim)+" of exporter 2", two.TotalBytes, 777.0)
		none := top(t, s, flowdata.TopQuery{Dimension: dim, Exporter: addr("192.0.2.9")})
		eq(t, string(dim)+" of an unknown exporter", [2]any{len(none.Items), none.TotalBytes}, [2]any{0, 0.0})
	}
}

func testMinuteTraffic(t *testing.T, newEngine NewEngine) {
	// The internal Flow of the phone is no traffic with the Internet.
	fs := append(deviceFlows(), withMAC(internal(t0.Add(-30*time.Minute), t0.Add(-30*time.Minute), 9999), phoneMAC))
	s := load(t, newEngine, fs...)
	a := t0.Add(-30 * time.Minute)
	traffic := func(kind flowdata.TrafficKind, byPeer bool, only string, from, to time.Time) []flowdata.TrafficRow {
		t.Helper()
		rows, err := s.MinuteTraffic(ctx, kind, from, to, byPeer, only, deviceState)
		must(t, err)
		return rows
	}
	row := func(subject string, bucket time.Time, rx, tx float64) flowdata.TrafficRow {
		return flowdata.TrafficRow{Subject: subject, Bucket: bucket, Rx: rx, Tx: tx}
	}
	const phone, laptop = "3c:5a:b4:00:00:01", "3c:5a:b4:00:00:02"

	// Devices: merged MACs are one Device; traffic with no MAC or from a router counts for none.
	devices := []flowdata.TrafficRow{row(phone, a, 0, 1000), row(phone, a.Add(time.Minute), 4000, 0), row(phone, a.Add(2*time.Minute), 0, 500), row(laptop, a, 0, 3000)}
	eq(t, "devices", traffic(flowdata.TrafficDevice, false, "", t0.Add(-time.Hour), t0), devices)
	eq(t, "one device", traffic(flowdata.TrafficDevice, false, phone, t0.Add(-time.Hour), t0), devices[:3])
	// By Remote IP country and ASN.
	byPeer := []flowdata.TrafficRow{
		{Subject: phone, Bucket: a, Country: "US", ASN: 64496, Tx: 1000},
		{Subject: phone, Bucket: a.Add(time.Minute), Country: "DE", ASN: 64497, Rx: 4000},
		{Subject: phone, Bucket: a.Add(2 * time.Minute), Country: "US", ASN: 64496, Tx: 500},
		{Subject: laptop, Bucket: a, Country: "DE", ASN: 64497, Tx: 3000},
	}
	eq(t, "devices by peer", traffic(flowdata.TrafficDevice, true, "", t0.Add(-time.Hour), t0), byPeer)
	// Local Hosts, by address.
	eq(t, "hosts", traffic(flowdata.TrafficHost, false, "", t0.Add(-time.Hour), t0), []flowdata.TrafficRow{
		row("192.168.88.1", a, 0, 700), row("192.168.88.44", a, 0, 1200), row("192.168.88.45", a.Add(time.Minute), 4000, 0),
		row("192.168.88.46", a.Add(2*time.Minute), 0, 500), row("192.168.88.47", a, 0, 3000), row("192.168.88.99", a, 0, 100),
	})
	// The whole network is one subject.
	eq(t, "network", traffic(flowdata.TrafficNetwork, false, "", t0.Add(-time.Hour), t0), []flowdata.TrafficRow{
		row("network", a, 0, 5000), row("network", a.Add(time.Minute), 4000, 0), row("network", a.Add(2*time.Minute), 0, 500),
	})
	// Buckets in [from, to).
	eq(t, "range ends before the second minute", len(traffic(flowdata.TrafficNetwork, false, "", t0.Add(-time.Hour), a.Add(time.Minute))), 1)
	eq(t, "empty range", len(traffic(flowdata.TrafficNetwork, false, "", t0.Add(-time.Hour), a)), 0)
	if _, err := s.MinuteTraffic(ctx, "colour", t0.Add(-time.Hour), t0, false, "", deviceState); err == nil {
		t.Error("an unknown kind of traffic is an error")
	}
}

// An ASN Owner's name is the one on the newest Flow that carried it, wherever it is read.
func testASNNames(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, withGeo(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0, 10), "AU", 64496, "Cloudflare, Inc."))
	eq(t, "name", s.ASNName(64496), "Cloudflare, Inc.")
	eq(t, "no name for another ASN", s.ASNName(64497), "")
	must(t, s.Write(ctx, []flow.Flow{withGeo(instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, t0.Add(time.Minute), 10), "AU", 64496, "Cloudflare")}))
	eq(t, "renamed", s.ASNName(64496), "Cloudflare")
	res := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopASNs, From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	eq(t, "Top ASNs", res.Items[0].ASNOrg, "Cloudflare")
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), ASN: 64496, HasASN: true})
	must(t, err)
	eq(t, "Flows", [2]any{p.Items[0].ASNOrg, p.Items[1].ASNOrg}, [2]any{"Cloudflare", "Cloudflare"})
}
