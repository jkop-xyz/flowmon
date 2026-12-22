package flowdatatest

import (
	"errors"
	"math"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/ipfix"
)

var flowCases = []testCase{
	{"FlowsFilterSortAndPage", testFlowsFilterSortAndPage},
	{"FlowsTiesPageWithoutOverlap", testFlowsTies},
	{"FlowsRangeAndErrors", testFlowsRange},
	{"FlowDetailKeepsEveryValue", testFlowDetail},
	{"FlowDetailOfMissingValues", testFlowDetailMissing},
	{"FlowDetailSaysWhichBiflowHalf", testBiflow},
	{"FlowIDsAreOpaqueAndMissOnGarbage", testFlowIDs},
	{"FlowsSortByDurationInMilliseconds", testDurationSort},
	{"FlowsTieOnObservationDomainPageWithoutOverlap", testDomainTies},
	{"FlowGroupsSumOverTheFilters", testFlowGroups},
}

// explorer is six Flows around a = 11:30, newest last; the number in a comment is how the
// cases below name each one. Durations equal their bytes in milliseconds, except F5's.
func explorer() []flow.Flow {
	a := t0.Add(-30 * time.Minute)
	f := func(dir flow.Direction, local, peer string, port uint16, end time.Time, bytes uint64) flow.Flow {
		return at(dir, local, peer, port, end.Add(-time.Duration(bytes)*time.Millisecond), end, bytes)
	}
	f1 := withGeo(f(flow.DirectionOutbound, "192.168.88.5", "198.51.100.1", 443, a, 100), "AU", 64496, "Example Net A")
	f2 := withGeo(f(flow.DirectionInbound, "192.168.88.5", "198.51.100.2", 53, a.Add(time.Minute), 300), "US", 64497, "Example Net B")
	f2.Protocol = 17
	f3 := withGeo(f(flow.DirectionOutbound, "192.168.88.6", "198.51.100.2", 53, a.Add(2*time.Minute), 200), "US", 64497, "Example Net B")
	f3.Protocol = 17
	f4 := f(flow.DirectionInternal, "192.168.88.6", "192.168.88.5", 445, a.Add(3*time.Minute), 50)
	f5 := instant(flow.DirectionTransit, "192.168.88.5", "198.51.100.1", 0, a.Add(-time.Minute), 7)
	f5.Local, f5.Peer, f5.LocalPort, f5.PeerPort = netip.Addr{}, netip.Addr{}, 0, 0 // no Local Host and no Peer
	f5.Src, f5.Dst, f5.SrcPort, f5.DstPort = addr("203.0.113.1"), addr("203.0.113.2"), 5000, 6000
	f6 := f(flow.DirectionOutbound, "192.168.88.5", "198.51.100.3", 443, a.Add(4*time.Minute), 100) // no GeoIP data
	return []flow.Flow{f1, f2, f3, f4, f5, f6}
}

func testFlowsFilterSortAndPage(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, explorer()...)
	base := flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0}
	list := func(change func(q *flowdata.FlowQuery)) flowdata.FlowPage {
		t.Helper()
		q := base
		if change != nil {
			change(&q)
		}
		p, err := s.Flows(ctx, q)
		must(t, err)
		return p
	}
	bytesOf := func(p flowdata.FlowPage) []uint64 {
		var out []uint64
		for _, it := range p.Items {
			out = append(out, it.Bytes)
		}
		return out
	}

	// Newest end first: F6 F4 F3 F2 F1 F5, by their bytes.
	all := list(nil)
	eq(t, "default order by bytes", bytesOf(all), []uint64{100, 50, 200, 300, 100, 7})
	eq(t, "total", all.Total, 6)
	if all.RawFrom == nil || !all.RawFrom.Equal(time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("RawFrom %v, want the start of the oldest day with Flows", all.RawFrom)
	}

	// Each filter keeps these Flows. F4 is internal from .6 to .5, so .5 has it too.
	for name, c := range map[string]struct {
		change func(q *flowdata.FlowQuery)
		want   int
	}{
		"local host .5":  {func(q *flowdata.FlowQuery) { q.LocalHosts = []string{"192.168.88.5"} }, 4}, // F1 F2 F6 F4
		"local host .6":  {func(q *flowdata.FlowQuery) { q.LocalHosts = []string{"192.168.88.6"} }, 2}, // F3 F4
		"no local hosts": {func(q *flowdata.FlowQuery) { q.LocalHosts = []string{} }, 0},               // none, not all
		"remote .2":      {func(q *flowdata.FlowQuery) { q.Remote = addr("198.51.100.2") }, 2},         // F2 F3
		// A Remote IP network. F4 is Internal and F5 Transit: neither has a Remote IP.
		"network /24":           {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("198.51.100.0/24") }, 4}, // F1 F2 F3 F6
		"network /16":           {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("198.51.0.0/16") }, 4},
		"network /8":            {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("198.0.0.0/8") }, 4},
		"network /31":           {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("198.51.100.2/31") }, 3}, // .2 and .3: F2 F3 F6
		"network /32":           {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("198.51.100.2/32") }, 2}, // F2 F3
		"not a longer octet":    {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("198.51.10.0/24") }, 0},  // 198.51.100.x isn't in it
		"network without flows": {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("203.0.113.0/24") }, 0},  // only F5's transit addresses
		"every network":         {func(q *flowdata.FlowQuery) { q.RemoteNet = prefix("0.0.0.0/0") }, 4},
		"asn 64497":             {func(q *flowdata.FlowQuery) { q.ASN, q.HasASN = 64497, true }, 2},        // F2 F3
		"unknown asn":           {func(q *flowdata.FlowQuery) { q.ASN, q.HasASN = 0, true }, 1},            // F6 only: Remote IPs without GeoIP data
		"country AU":            {func(q *flowdata.FlowQuery) { q.Country = "AU" }, 1},                     // F1
		"country US":            {func(q *flowdata.FlowQuery) { q.Country = "US" }, 2},                     // F2 F3
		"protocol udp":          {func(q *flowdata.FlowQuery) { q.Protocol, q.HasProtocol = 17, true }, 2}, // F2 F3
		"protocol tcp":          {func(q *flowdata.FlowQuery) { q.Protocol, q.HasProtocol = 6, true }, 4},  // the rest
		"protocol 0 is none":    {func(q *flowdata.FlowQuery) { q.Protocol, q.HasProtocol = 0, true }, 0},  // set, and nothing has it
		"port 53":               {func(q *flowdata.FlowQuery) { q.Port = 53 }, 2},                          // F2 F3
		"port of a transit":     {func(q *flowdata.FlowQuery) { q.Port = 6000 }, 1},                        // F5's destination port
		"source port":           {func(q *flowdata.FlowQuery) { q.Port = 5000 }, 1},                        // F5's source port
		"internal and transit": {func(q *flowdata.FlowQuery) {
			q.Directions = []flow.Direction{flow.DirectionInternal, flow.DirectionTransit}
		}, 2}, // F4 F5
		"outbound":         {func(q *flowdata.FlowQuery) { q.Directions = []flow.Direction{flow.DirectionOutbound} }, 3}, // F1 F3 F6
		"this exporter":    {func(q *flowdata.FlowQuery) { q.Exporter = exporter }, 6},
		"another exporter": {func(q *flowdata.FlowQuery) { q.Exporter = exporter2 }, 0},
		// From 11:30:30 to 11:32:30 overlaps F2 (ends 11:31) and F3 (ends 11:32) only.
		"range": {func(q *flowdata.FlowQuery) {
			q.From, q.To = t0.Add(-30*time.Minute+30*time.Second), t0.Add(-30*time.Minute+150*time.Second)
		}, 2},
	} {
		if got := list(c.change); got.Total != c.want || len(got.Items) != c.want {
			t.Errorf("%s: total %d with %d items, want %d", name, got.Total, len(got.Items), c.want)
		}
	}

	// Sorts. F1 and F6 tie on bytes and on duration; the suite asks only that they come
	// out together, in an order that doesn't change (see FlowsTiesPageWithoutOverlap).
	eq(t, "by bytes", bytesOf(list(func(q *flowdata.FlowQuery) { q.Sort = flowdata.SortBytes })), []uint64{300, 200, 100, 100, 50, 7})
	eq(t, "by bytes ascending", bytesOf(list(func(q *flowdata.FlowQuery) { q.Sort, q.Asc = flowdata.SortBytes, true })), []uint64{7, 50, 100, 100, 200, 300})
	eq(t, "by duration ascending", bytesOf(list(func(q *flowdata.FlowQuery) { q.Sort, q.Asc = flowdata.SortDuration, true })), []uint64{7, 50, 100, 100, 200, 300})
	eq(t, "by start ascending", bytesOf(list(func(q *flowdata.FlowQuery) { q.Sort, q.Asc = flowdata.SortStart, true })), []uint64{7, 100, 300, 200, 50, 100})
	eq(t, "by packets, all 1 packet: still a full list", len(list(func(q *flowdata.FlowQuery) { q.Sort = flowdata.SortPackets }).Items), 6)

	// Pages of two, in the default order.
	var paged []uint64
	for off := 0; off < 6; off += 2 {
		p := list(func(q *flowdata.FlowQuery) { q.Limit, q.Offset = 2, off })
		eq(t, "total of a page", p.Total, 6)
		paged = append(paged, bytesOf(p)...)
	}
	eq(t, "pages joined", paged, []uint64{100, 50, 200, 300, 100, 7})
	eq(t, "past the end", len(list(func(q *flowdata.FlowQuery) { q.Limit, q.Offset = 2, 6 }).Items), 0)

	// What an item says: F2, the inbound UDP Flow of .5 from 198.51.100.2 port 53.
	var f2 flowdata.FlowItem
	for _, it := range all.Items {
		if it.Bytes == 300 {
			f2 = it
		}
	}
	f2.ID = ""
	eq(t, "item F2", f2, flowdata.FlowItem{
		Exporter: "192.0.2.1", Start: t0.Add(-29*time.Minute - 300*time.Millisecond), End: t0.Add(-29 * time.Minute), Direction: "inbound",
		Src: "198.51.100.2", Dst: "192.168.88.5", SrcPort: 53, DstPort: 50000, LocalHost: "192.168.88.5", LocalPort: 50000,
		Peer: "198.51.100.2", PeerPort: 53, Protocol: 17, ServicePort: 53, Bytes: 300, Packets: 1,
		Country: "US", ASN: 64497, ASNOrg: "Example Net B",
	})
	// The transit Flow has no Local Host, no Peer and no GeoIP data, and its service is its destination.
	for _, it := range all.Items {
		if it.Bytes == 7 {
			if it.LocalHost != "" || it.Peer != "" || it.Country != "" || it.ASN != 0 || it.Direction != "transit" || it.ServicePort != 5000 {
				t.Errorf("transit item %+v", it)
			}
		}
	}
}

// Ties in a sort must not make pages overlap or skip: three Flows alike in everything
// the sort looks at, read a page at a time and read again.
func testFlowsTies(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-10 * time.Minute)
	s := load(t, newEngine,
		instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, a, 10),
		instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.2", 443, a, 10),
		instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.3", 443, a, 10),
	)
	for _, sort := range []flowdata.FlowSort{flowdata.SortEnd, flowdata.SortStart, flowdata.SortBytes, flowdata.SortPackets, flowdata.SortDuration} {
		for _, asc := range []bool{false, true} {
			var first []string
			for round := range 2 {
				var peers []string
				for off := 0; off < 3; off++ {
					p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0, Sort: sort, Asc: asc, Limit: 1, Offset: off})
					must(t, err)
					if len(p.Items) != 1 {
						t.Fatalf("sort %s: page %d has %d items", sort, off, len(p.Items))
					}
					peers = append(peers, p.Items[0].Peer)
				}
				if round == 0 {
					first = peers
					got := slices.Sorted(slices.Values(peers))
					eq(t, "sort "+string(sort)+": the three pages together", got, []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"})
				} else {
					eq(t, "sort "+string(sort)+": the same order again", peers, first)
				}
			}
		}
	}
}

func testFlowsRange(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, outbound(t0, t0.Add(time.Second), 1))
	for name, q := range map[string]flowdata.FlowQuery{
		"empty range":    {From: t0, To: t0},
		"backwards":      {From: t0, To: t0.Add(-time.Hour)},
		"over two years": {From: t0, To: t0.Add(800 * 24 * time.Hour)},
	} {
		if _, err := s.Flows(ctx, q); !errors.Is(err, flowdata.ErrInvalidRange) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), Sort: "colour"}); !errors.Is(err, flowdata.ErrUnknownSort) {
		t.Errorf("unknown sort: %v", err)
	}
	// An engine with nothing in the range answers an empty page, not an error.
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(100 * 24 * time.Hour), To: t0.Add(101 * 24 * time.Hour)})
	if err != nil || p.Total != 0 || p.Items == nil || len(p.Items) != 0 {
		t.Errorf("empty range of days: %+v, %v", p, err)
	}
}

// extreme is a Flow with every number at its limit and times in a zone far from UTC.
func extreme() flow.Flow {
	zone := time.FixedZone("UTC+14", 14*3600)
	end := time.Date(2026, 11, 19, 13, 59, 59, 999999000, zone) // 23:59:59.999999 UTC the day before
	f := outbound(end.Add(-2*time.Second), end, math.MaxUint64)
	f.ObservationDomain = math.MaxUint32
	f.Received, f.ExportTime = end.Add(time.Second), end.Add(500*time.Millisecond)
	f.TimeEstimated = true
	f.Packets = math.MaxUint64
	f.Protocol, f.SrcPort, f.DstPort = 255, math.MaxUint16, 0
	f.Local, f.Src, f.LocalPort = addr("2001:db8::44"), addr("2001:db8::44"), math.MaxUint16
	f.Peer, f.Dst, f.PeerPort = addr("2001:db8:1::1"), addr("2001:db8:1::1"), 0
	f.PostNATSrc, f.PostNATDst, f.PostNATSrcPort, f.PostNATDstPort = addr("203.0.113.9"), addr("198.51.100.77"), 1024, math.MaxUint16
	f.IngressInterface, f.EgressInterface = math.MaxUint32, 1
	f.PeerCountry, f.PeerASN, f.PeerASNOrg = "ZZ", math.MaxUint32, "Largest Net"
	f.SamplingRate = math.MaxUint32
	f.LocalMAC, f.Domain = phoneMAC, "www.example.com"
	return f
}

func testFlowDetail(t *testing.T, newEngine NewEngine) {
	f := extreme()
	f.Fields = flow.EncodeFields([]ipfix.Field{{Spec: ipfix.FieldSpec{ID: 8, Length: 4}, Raw: []byte{192, 0, 2, 7}}})
	s := load(t, newEngine, f)
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: f.Start.Add(-time.Hour), To: f.End.Add(time.Hour)})
	must(t, err)
	if len(p.Items) != 1 {
		t.Fatalf("%+v", p)
	}
	it := p.Items[0]
	eq(t, "list item", flowdata.FlowItem{
		ID: it.ID, Exporter: "192.0.2.1", Start: f.Start.UTC(), End: f.End.UTC(), Direction: "outbound", Src: "2001:db8::44", Dst: "2001:db8:1::1",
		SrcPort: math.MaxUint16, DstPort: 0, LocalHost: "2001:db8::44", LocalPort: math.MaxUint16, Peer: "2001:db8:1::1", PeerPort: 0,
		Protocol: 255, ServicePort: math.MaxUint16, Bytes: math.MaxUint64, Packets: math.MaxUint64, SamplingRate: math.MaxUint32,
		Country: "ZZ", ASN: math.MaxUint32, ASNOrg: "Largest Net", Domain: "www.example.com",
	}, it)
	// Times come back as the same instants in UTC, whatever zone they went in with.
	if it.Start.Location() != time.UTC || it.End.Location() != time.UTC {
		t.Errorf("zones %v %v, want UTC", it.Start.Location(), it.End.Location())
	}
	if it.Start.Equal(f.Start) != true || !it.End.Equal(time.Date(2026, 11, 18, 23, 59, 59, 999999000, time.UTC)) {
		t.Errorf("times %v – %v", it.Start, it.End)
	}

	d, err := s.Flow(ctx, it.ID)
	must(t, err)
	d.Fields = nil
	want := flowdata.FlowDetail{
		FlowItem: it, ObservationDomain: math.MaxUint32, Received: f.Received.UTC(), ExportTime: f.ExportTime.UTC(), TimeEstimated: true,
		PostNATSrc: "203.0.113.9", PostNATDst: "198.51.100.77", PostNATSrcPort: 1024, PostNATDstPort: math.MaxUint16,
		IngressInterface: math.MaxUint32, EgressInterface: 1,
	}
	eq(t, "detail", d, want)
	d, _ = s.Flow(ctx, it.ID)
	if len(d.Fields) != 1 || d.Fields[0].Name != "sourceIPv4Address" || d.Fields[0].Value != "192.0.2.7" {
		t.Errorf("fields %+v", d.Fields)
	}
}

// Zero is a value, empty is none: the detail of a Flow with no NAT, no names and every
// number zero says nothing it wasn't told.
func testFlowDetailMissing(t *testing.T, newEngine NewEngine) {
	f := outbound(t0, t0, 0)
	f.Packets, f.Protocol, f.SrcPort, f.DstPort, f.LocalPort, f.PeerPort = 0, 0, 0, 0, 0, 0
	s := load(t, newEngine, f)
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	must(t, err)
	if len(p.Items) != 1 {
		t.Fatalf("%+v", p)
	}
	d, err := s.Flow(ctx, p.Items[0].ID)
	must(t, err)
	if d.PostNATSrc != "" || d.PostNATDst != "" || d.PostNATSrcPort != 0 || d.Domain != "" || d.Country != "" || d.ASN != 0 || d.ASNOrg != "" ||
		d.SamplingRate != 0 || d.Bytes != 0 || d.Packets != 0 || d.Protocol != 0 || d.ServicePort != 0 || d.TimeEstimated || d.Biflow != "" {
		t.Errorf("detail says more than it knows: %+v", d)
	}
	if d.LocalHost != "192.168.88.44" || d.Peer != "198.51.100.1" {
		t.Errorf("hosts %q %q", d.LocalHost, d.Peer)
	}
}

func testBiflow(t *testing.T, newEngine NewEngine) {
	fs := explorer()[:2]
	// One biflow record whose source is .5: F1 went out to its destination, and F2 is its
	// reverse half, from the other end back to the source.
	fields := flow.EncodeFields([]ipfix.Field{
		{Spec: ipfix.FieldSpec{ID: 8, Length: 4}, Raw: []byte{192, 168, 88, 5}},
		{Spec: ipfix.FieldSpec{Enterprise: ipfix.EnterpriseReverse, ID: 1, Length: 4}, Raw: []byte{0, 0, 1, 44}},
	})
	fs[0].Fields, fs[1].Fields = fields, fields
	fs[0].Src, fs[1].Dst = addr("192.168.88.5"), addr("192.168.88.5")
	s := load(t, newEngine, fs...)
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0, Asc: true, Sort: flowdata.SortStart})
	must(t, err)
	got := map[string]string{}
	var reverse flowdata.FlowDetail
	for _, it := range p.Items {
		d, err := s.Flow(ctx, it.ID)
		must(t, err)
		got[d.Src] = d.Biflow
		if d.Biflow == "reverse" {
			reverse = d
		}
	}
	eq(t, "halves by source", got, map[string]string{"192.168.88.5": "forward", "198.51.100.2": "reverse"})
	if len(reverse.Fields) != 2 || reverse.Fields[1].Name != "reverseOctetDeltaCount" || reverse.Fields[1].Value != "300" {
		t.Errorf("reverse field %+v", reverse.Fields)
	}
}

func testFlowIDs(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, explorer()...)
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0})
	must(t, err)
	id := p.Items[0].ID
	for _, bad := range []string{"", "not-base64!", "YWJj", "0", id[:len(id)-4], id + "AAAA"} {
		if _, err := s.Flow(ctx, bad); !errors.Is(err, flowdata.ErrNotFound) {
			t.Errorf("Flow(%q): %v, want ErrNotFound", bad, err)
		}
	}
	// A Flow's ID is stable: the same Flow listed again has it.
	again, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0, Limit: 1})
	must(t, err)
	eq(t, "same ID when listed again", again.Items[0].ID, id)
	// The ID is made from the Flow's key, whichever engine lists it, so a shared link opens
	// the same Flow on every engine.
	it := p.Items[0]
	f := explorer()[5] // the newest, F6
	eq(t, "ID is the Flow's key", id, flowdata.FlowKey{Exporter: it.Exporter, Domain: f.ObservationDomain, Received: f.Received.UTC(),
		Start: f.Start.UTC(), End: f.End.UTC(), Src: f.Src.String(), Dst: f.Dst.String(), SrcPort: f.SrcPort, DstPort: f.DstPort,
		Protocol: f.Protocol, Bytes: f.Bytes}.String())
	// IDs of different Flows differ.
	seen := map[string]bool{}
	for _, it := range p.Items {
		seen[it.ID] = true
	}
	eq(t, "distinct IDs", len(seen), 6)
}

// Duration is counted in milliseconds: A (0 to 1.000900 s) and B (0.000500 to 1.001300 s)
// are 1.0009 and 1.0008 s long, but cross 1000 and 1001 millisecond marks, so B is longer.
func testDurationSort(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-10 * time.Minute)
	fa := outbound(a, a.Add(time.Second+900*time.Microsecond), 1)
	fb := outbound(a.Add(500*time.Microsecond), a.Add(time.Second+1300*time.Microsecond), 2)
	s := load(t, newEngine, fa, fb)
	p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0, Sort: flowdata.SortDuration})
	must(t, err)
	eq(t, "longest first, by bytes", []uint64{p.Items[0].Bytes, p.Items[1].Bytes}, []uint64{2, 1})
}

// Flows that differ only in observation domain have different IDs, so they must keep
// their places from page to page.
func testDomainTies(t *testing.T, newEngine NewEngine) {
	a := t0.Add(-10 * time.Minute)
	var fs []flow.Flow
	for d := uint32(1); d <= 3; d++ {
		f := instant(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", 443, a, 10)
		f.ObservationDomain = d
		fs = append(fs, f)
	}
	s := load(t, newEngine, fs...)
	for _, asc := range []bool{false, true} {
		var ids []string
		for off := 0; off < 3; off++ {
			p, err := s.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0, Asc: asc, Limit: 1, Offset: off})
			must(t, err)
			ids = append(ids, p.Items[0].ID)
		}
		if got := slices.Compact(slices.Sorted(slices.Values(ids))); len(got) != 3 {
			t.Errorf("asc=%v: pages gave %d distinct Flows, want 3", asc, len(got))
		}
		d, err := s.Flow(ctx, ids[0])
		must(t, err)
		eq(t, "ties break by the lowest domain first, in either direction", d.ObservationDomain, uint32(1))
	}
}

// Grouped, the explorer's Flows sum by either end, by Service or by Exporter, the most
// bytes first; F4 is Internal, so it counts under both of its ends.
func testFlowGroups(t *testing.T, newEngine NewEngine) {
	s := load(t, newEngine, explorer()...)
	base := flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0}
	group := func(by flowdata.FlowGroupBy, change func(q *flowdata.FlowQuery)) flowdata.FlowGroupPage {
		t.Helper()
		q := base
		if change != nil {
			change(&q)
		}
		p, err := s.FlowGroups(ctx, q, by)
		must(t, err)
		return p
	}
	g := func(key string, flows, bytes uint64) flowdata.FlowGroup {
		return flowdata.FlowGroup{Key: key, Flows: flows, Bytes: bytes, Packets: flows}
	}
	internal := func(fg flowdata.FlowGroup) flowdata.FlowGroup { fg.Internal = true; return fg }
	service := func(protocol uint8, port uint16, flows, bytes uint64) flowdata.FlowGroup {
		fg := g("", flows, bytes)
		fg.Protocol, fg.ServicePort = protocol, port
		return fg
	}

	hosts := group(flowdata.GroupLocalHost, nil)
	eq(t, "by Local Host: F5 has none", hosts.Groups, []flowdata.FlowGroup{
		g("192.168.88.5", 4, 550), g("192.168.88.6", 2, 250), g("", 1, 7),
	})
	eq(t, "total", hosts.Total, 3)
	if hosts.RawFrom == nil {
		t.Error("RawFrom nil, want the start of the oldest day with Flows")
	}
	eq(t, "by Peer: ties by address", group(flowdata.GroupPeer, nil).Groups, []flowdata.FlowGroup{
		g("198.51.100.2", 2, 500), g("198.51.100.1", 1, 100), g("198.51.100.3", 1, 100),
		internal(g("192.168.88.5", 1, 50)), internal(g("192.168.88.6", 1, 50)), g("", 1, 7),
	})
	// F4's Service is the Peer's port 445; F5, Transit, takes the lower of two high ports.
	eq(t, "by Service", group(flowdata.GroupService, nil).Groups, []flowdata.FlowGroup{
		service(17, 53, 2, 500), service(6, 443, 2, 200), service(6, 445, 1, 50), service(6, 5000, 1, 7),
	})
	eq(t, "by Exporter", group(flowdata.GroupExporter, nil).Groups, []flowdata.FlowGroup{g(exporter.String(), 6, 757)})

	eq(t, "the filters apply", group(flowdata.GroupLocalHost, func(q *flowdata.FlowQuery) { q.Protocol, q.HasProtocol = 17, true }).Groups,
		[]flowdata.FlowGroup{g("192.168.88.5", 1, 300), g("192.168.88.6", 1, 200)})
	capped := group(flowdata.GroupPeer, func(q *flowdata.FlowQuery) { q.Limit = 2 })
	eq(t, "capped", capped.Groups, []flowdata.FlowGroup{g("198.51.100.2", 2, 500), g("198.51.100.1", 1, 100)})
	eq(t, "total when capped", capped.Total, 6)
	eq(t, "nothing matches", len(group(flowdata.GroupPeer, func(q *flowdata.FlowQuery) { q.Port = 9 }).Groups), 0)

	if _, err := s.FlowGroups(ctx, base, "colour"); !errors.Is(err, flowdata.ErrUnknownGroup) {
		t.Errorf("unknown grouping: %v, want ErrUnknownGroup", err)
	}
	if _, err := s.FlowGroups(ctx, flowdata.FlowQuery{From: t0, To: t0}, flowdata.GroupPeer); !errors.Is(err, flowdata.ErrInvalidRange) {
		t.Errorf("empty range: %v, want ErrInvalidRange", err)
	}
}
