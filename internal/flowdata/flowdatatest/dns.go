package flowdatatest

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var dnsCases = []testCase{
	{"DNSQueriesRoundTrip", testDNSRoundTrip},
	{"DNSQueriesRangeLimitAndOrder", testDNSRange},
	{"LatestDNSIsPerSourceWithTies", testLatestDNS},
	{"DNSSummary", testDNSSummary},
	{"DNSSummaryTiesAreOrderedByName", testDNSSummaryTies},
	{"DNSSummaryChartCountsEveryQuery", testDNSChart},
	{"DNSSummaryChartKeepsLateLookupsInTheirPoint", testDNSChartLate},
	{"DNSSummaryOfARangeWithoutQueriesHasNoPoints", testDNSSummaryNoDays},
}

func sameQuery(t *testing.T, i int, got, want flowdata.DNSQuery) {
	t.Helper()
	if !got.Time.Equal(want.Time) || got.Source != want.Source || got.Client != want.Client || got.ClientName != want.ClientName ||
		got.Name != want.Name || got.Registrable != want.Registrable || got.Type != want.Type || got.Status != want.Status ||
		!slices.Equal(got.Answers, want.Answers) || !slices.Equal(got.CNAMEs, want.CNAMEs) || got.Blocked != want.Blocked ||
		got.Reason != want.Reason || got.Rule != want.Rule || got.Upstream != want.Upstream || got.Elapsed != want.Elapsed ||
		got.Cached != want.Cached || got.Protocol != want.Protocol {
		t.Errorf("query %d:\n got: %+v\nwant: %+v", i, got, want)
	}
}

func testDNSRoundTrip(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	// One a day before t0 with two answers, one of them IPv6, and one with every field set.
	// The last is the emptiest query there is: nothing answered, nothing blocked, no names.
	before := query(time.Date(2026, 11, 17, 23, 59, 59, 999999000, time.UTC), "192.168.88.44", "example.com", "198.51.100.14", "2001:db8:21f:cb07::8b2c")
	full := query(t0.Add(123456*time.Microsecond), "192.168.88.45", "www.example.org", "203.0.113.4")
	full.CNAMEs = []string{"cdn.example.net", "edge.example.net"}
	full.Blocked, full.Reason, full.Rule, full.ClientName, full.Cached, full.Protocol, full.Status = true, "FilteredBlackList", "||example.org^", "phone", true, "doh", "NXDOMAIN"
	full.Registrable, full.Type, full.Source = "example.org", "AAAA", "b2"
	empty := flowdata.DNSQuery{Time: t0.Add(time.Second), Client: addr("2001:db8::44"), Name: "x.example", Type: "A"}
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{before, full, empty}))

	days, err := s.Days(ctx, flowdata.TableDNS)
	must(t, err)
	eq(t, "DNS days", days, []time.Time{time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)})
	out, err := s.DNSQueries(ctx, t0.Add(-48*time.Hour), t0.Add(time.Hour), 10)
	must(t, err)
	if len(out) != 3 {
		t.Fatalf("read %d queries: %+v", len(out), out)
	}
	for i, want := range []flowdata.DNSQuery{before, full, empty} {
		sameQuery(t, i, out[i], want)
	}
	if out[0].Time.Location() != time.UTC {
		t.Errorf("zone %v, want UTC", out[0].Time.Location())
	}
}

func testDNSRange(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	var qs []flowdata.DNSQuery
	for i := range 5 {
		qs = append(qs, query(t0.Add(time.Duration(i)*time.Minute), "192.168.88.44", fmt.Sprintf("n%d.example", i)))
	}
	// Two at one instant: ordered by source, client and name.
	same := query(t0.Add(2*time.Minute), "192.168.88.45", "same.example")
	qs = append(qs, same)
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{qs[4], qs[2], qs[5], qs[0], qs[3], qs[1]}))
	names := func(from, to time.Time, limit int) []string {
		t.Helper()
		out, err := s.DNSQueries(ctx, from, to, limit)
		must(t, err)
		var n []string
		for _, q := range out {
			n = append(n, q.Name)
		}
		return n
	}
	eq(t, "oldest first, ties by client", names(t0, t0.Add(time.Hour), 10), []string{"n0.example", "n1.example", "n2.example", "same.example", "n3.example", "n4.example"})
	eq(t, "limit", names(t0, t0.Add(time.Hour), 2), []string{"n0.example", "n1.example"})
	eq(t, "the end is not in the range", names(t0, t0.Add(2*time.Minute), 10), []string{"n0.example", "n1.example"})
	eq(t, "the start is", names(t0.Add(4*time.Minute), t0.Add(time.Hour), 10), []string{"n4.example"})
}

func testLatestDNS(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	at0, qs, err := s.LatestDNS(ctx, "a1", time.Minute)
	must(t, err)
	if !at0.IsZero() || qs != nil {
		t.Fatalf("empty store: %v %v", at0, qs)
	}
	other := query(t0.Add(time.Minute), "192.168.88.9", "other.example")
	other.Source = "b2"
	day := t0.Truncate(24 * time.Hour)
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{
		query(t0.Add(-time.Hour), "192.168.88.44", "old.example"),
		query(day.Add(-30*time.Second), "192.168.88.46", "late.example"), // the day before, within the minute asked for
		query(t0, "192.168.88.44", "a.example"),
		query(t0, "192.168.88.45", "b.example"),
		other,
	}))
	latest, qs, err := s.LatestDNS(ctx, "a1", time.Minute)
	must(t, err)
	if !latest.Equal(t0) || len(qs) != 2 {
		t.Errorf("latest of a1: %v %+v; want both queries at t0, not b2's later one", latest, qs)
	}
	// A minute before a newest query just after midnight reaches into the day before.
	midnightQ := query(day.Add(10*time.Second), "192.168.88.47", "midnight.example")
	midnightQ.Source = "c3"
	late := query(day.Add(-30*time.Second), "192.168.88.46", "late.example")
	late.Source = "c3"
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{midnightQ, late}))
	latest, qs, err = s.LatestDNS(ctx, "c3", time.Minute)
	must(t, err)
	if len(qs) != 2 || !latest.Equal(day.Add(10*time.Second)) {
		t.Errorf("latest of c3: %v %+v; want both sides of midnight", latest, qs)
	}
}

// summaryQueries are four lookups by two clients: 12:00 www.bbc.co.uk (.44), 12:01
// news.bbc.co.uk (.45, 40 ms), 12:02 a blocked ads.tracker.example (.45, no upstream) and
// 12:03 a cached www.bbc.co.uk (.44).
func summaryQueries() []flowdata.DNSQuery {
	blocked := query(t0.Add(2*time.Minute), "192.168.88.45", "ads.tracker.example")
	blocked.Registrable, blocked.Blocked, blocked.Upstream = "tracker.example", true, ""
	cached := query(t0.Add(3*time.Minute), "192.168.88.44", "www.bbc.co.uk", "198.51.100.81")
	cached.Registrable, cached.Cached = "bbc.co.uk", true
	www := query(t0, "192.168.88.44", "www.bbc.co.uk", "198.51.100.81")
	www.Registrable = "bbc.co.uk"
	news := query(t0.Add(time.Minute), "192.168.88.45", "news.bbc.co.uk", "198.51.100.82")
	news.Registrable, news.Elapsed = "bbc.co.uk", 40*time.Millisecond
	return []flowdata.DNSQuery{www, news, blocked, cached}
}

func testDNSSummary(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	must(t, s.WriteDNS(ctx, summaryQueries()))
	f := flowdata.DNSFilter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)}
	all, err := s.DNSSummary(ctx, f)
	must(t, err)
	eq(t, "totals", [5]int{all.Queries, all.Blocked, all.Clients, all.StepSeconds, len(all.Points)}, [5]int{4, 1, 2, 60, 120})
	eq(t, "top names", all.TopNames, []flowdata.DNSName{
		{Name: "bbc.co.uk", Queries: 3, Clients: 2, Last: t0.Add(3 * time.Minute)},
		{Name: "tracker.example", Queries: 1, Blocked: 1, Clients: 1, Last: t0.Add(2 * time.Minute)},
	})
	eq(t, "top blocked", all.TopBlocked, []flowdata.DNSName{{Name: "tracker.example", Queries: 1, Blocked: 1, Clients: 1, Last: t0.Add(2 * time.Minute)}})
	eq(t, "top clients", all.TopClients, []flowdata.DNSClient{
		{Client: "192.168.88.44", Queries: 2, Last: t0.Add(3 * time.Minute)},
		{Client: "192.168.88.45", Queries: 2, Blocked: 1, Last: t0.Add(2 * time.Minute)},
	})
	// Only the 2 lookups that went upstream count: 12.5 ms and 40 ms average 26.25 ms.
	if len(all.Upstreams) != 1 || all.Upstreams[0].Queries != 2 || !near(all.Upstreams[0].AvgMs, 26.25) {
		t.Errorf("upstreams %+v", all.Upstreams)
	}
	if all.Since == nil || !all.Since.Equal(t0.Truncate(24*time.Hour)) {
		t.Errorf("Since %v, want the start of the oldest day of queries", all.Since)
	}
	// The chart has a point per minute: lookups at minutes 0 to 3 of the second hour.
	var charted []float64
	for _, p := range all.Points[60:64] {
		charted = append(charted, p.Queries)
	}
	eq(t, "chart minutes", charted, []float64{1, 1, 1, 1})
	eq(t, "blocked in the chart", all.Points[62].Blocked, 1.0)

	f.Clients = []string{"192.168.88.45"}
	host, err := s.DNSSummary(ctx, f)
	must(t, err)
	eq(t, "one client", [2]int{host.Queries, host.Blocked}, [2]int{2, 1})
	f.Clients = []string{}
	none, err := s.DNSSummary(ctx, f)
	must(t, err)
	eq(t, "no clients", none.Queries, 0)
	f.Clients, f.Domain = nil, "bbc.co.uk"
	dom, err := s.DNSSummary(ctx, f)
	must(t, err)
	eq(t, "one domain", [2]any{dom.Queries, len(dom.TopNames)}, [2]any{3, 2})
	eq(t, "full names under it", []string{dom.TopNames[0].Name, dom.TopNames[1].Name}, []string{"www.bbc.co.uk", "news.bbc.co.uk"}) // 2 lookups, then 1
	eq(t, "answers", dom.Answers, []flowdata.DNSAnswer{
		{Address: "198.51.100.81", Queries: 2, Last: t0.Add(3 * time.Minute)},
		{Address: "198.51.100.82", Queries: 1, Last: t0.Add(time.Minute)},
	})
	empty, err := newEngine(t).DNSSummary(ctx, flowdata.DNSFilter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	must(t, err)
	if empty.Queries != 0 || empty.Since != nil {
		t.Errorf("empty store: %+v", empty)
	}
}

func testDNSSummaryTies(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	var qs []flowdata.DNSQuery
	for i, n := range []string{"c.example", "a.example", "b.example"} {
		q := query(t0.Add(time.Duration(i)*time.Minute), "192.168.88.44", n)
		q.Blocked, q.Upstream = true, ""
		qs = append(qs, q)
	}
	must(t, s.WriteDNS(ctx, qs))
	sum, err := s.DNSSummary(ctx, flowdata.DNSFilter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	must(t, err)
	var names, blocked []string
	for _, n := range sum.TopNames {
		names = append(names, n.Name)
	}
	for _, n := range sum.TopBlocked {
		blocked = append(blocked, n.Name)
	}
	want := []string{"a.example", "b.example", "c.example"}
	eq(t, "top names", names, want)
	eq(t, "top blocked", blocked, want)
}

// Every range's chart holds every lookup in it, whatever its step.
func testDNSChart(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	var qs []flowdata.DNSQuery
	for i := range 5 {
		qs = append(qs, query(t0.Add(-time.Duration(i)*7*time.Minute), "192.168.88.44", "www.bbc.co.uk"))
	}
	must(t, s.WriteDNS(ctx, qs))
	steps := map[time.Duration]int{time.Hour: 60}
	for _, r := range []time.Duration{time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour, 730 * 24 * time.Hour} {
		res, err := s.DNSSummary(ctx, flowdata.DNSFilter{From: t0.Add(time.Minute - r), To: t0.Add(time.Minute)})
		must(t, err)
		var charted float64
		for _, p := range res.Points {
			charted += p.Queries * float64(res.StepSeconds) / 60 // a point is lookups per minute
		}
		if res.Queries != 5 || math.Round(charted) != 5 {
			t.Errorf("range %v (step %ds): %d lookups, %v on the chart; want 5 on both", r, res.StepSeconds, res.Queries, charted)
		}
		if want, ok := steps[r]; ok && res.StepSeconds != want {
			t.Errorf("range %v: step %d s, want %d", r, res.StepSeconds, want)
		}
	}
}

func testDNSChartLate(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	// 11:59:59.7 belongs to the 11:59 point of an hour's chart, not the next.
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{query(t0.Add(-300*time.Millisecond), "192.168.88.44", "www.bbc.co.uk")}))
	res, err := s.DNSSummary(ctx, flowdata.DNSFilter{From: t0.Add(-time.Hour), To: t0})
	must(t, err)
	last := res.Points[len(res.Points)-1]
	if res.StepSeconds != 60 || last.Queries != 1 || !last.T.Equal(t0.Add(-time.Minute)) {
		t.Errorf("last point %+v (step %ds); want the lookup in the 11:59 point", last, res.StepSeconds)
	}
}

// A range that no day of queries touches has no chart, though other days have queries.
func testDNSSummaryNoDays(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	must(t, s.WriteDNS(ctx, []flowdata.DNSQuery{query(t0, "192.168.88.44", "www.bbc.co.uk")}))
	res, err := s.DNSSummary(ctx, flowdata.DNSFilter{From: t0.Add(-72 * time.Hour), To: t0.Add(-48 * time.Hour)})
	must(t, err)
	if len(res.Points) != 0 || res.Points == nil || res.Queries != 0 || res.Since == nil {
		t.Errorf("points %v (nil %v), queries %d, since %v; want an empty chart of no queries that still says since when queries are kept", res.Points, res.Points == nil, res.Queries, res.Since)
	}
}
