package flowdatatest

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var remoteCases = []testCase{
	{"TopRemoteKeepsTopByBytesAndByFlowsPlusOther", testRemoteKeeps},
	{"TopRemoteSpreadsAndRebuildsAfterLateFlows", testRemoteLate},
	{"TopRemoteIPsFromRawFlowsAndLists", testRemoteQueries},
	{"RemoteIPsOverAShortPastWindowSayWhichHoursTheyCount", testRemoteWholePeriods},
	{"TopRemoteIPsSortByEachColumn", testRemoteSort},
	{"TopRemoteIPsTiesAreOrderedByAddress", testRemoteTies},
	{"TopRemoteIPsOfLocalHosts", testRemoteLocalHosts},
	{"TopRemoteIPsCountEstimates", testRemoteSampled},
}

func peerFlow(peer string, start, end time.Time, bytes uint64) flow.Flow {
	return at(flow.DirectionOutbound, "192.168.88.44", peer, 443, start, end, bytes)
}

func testRemoteKeeps(t *testing.T, newEngine NewEngine) {
	var fs []flow.Flow
	var all float64
	when := t0.Add(10 * time.Minute)
	for i := 1; i <= 60; i++ {
		peer := fmt.Sprintf("203.0.113.%d", i)
		fs = append(fs, peerFlow(peer, when, when, uint64(i*1000)))
		all += float64(i * 1000)
		if i <= 5 { // chatty but small: in the top by Flow count only
			for range 99 {
				fs = append(fs, peerFlow(peer, when, when, 1))
				all++
			}
		}
	}
	s := load(t, newEngine, fs...)
	n, err := s.BuildTopRemote(ctx, t0.Add(2*time.Hour), 5*time.Minute)
	must(t, err)
	if n == 0 {
		t.Error("nothing was built")
	}
	day := t0.Truncate(24 * time.Hour)
	rs := rows(t, s, flowdata.TableTopRemoteHour, day)
	var kept int
	var other float64
	for i, ip := range column(t, flowdata.TableTopRemoteHour, rs, "remote_ip") {
		if ip == "" {
			other += column(t, flowdata.TableTopRemoteHour, rs, "bytes_tx")[i].(float64)
		} else {
			kept++
		}
	}
	// Kept: the top 50 by bytes (11..60) and the five chatty ones (1..5); other: 6..10.
	eq(t, "kept, other, total", [3]float64{float64(kept), other, sumColumn(t, flowdata.TableTopRemoteHour, rs, "bytes_tx")}, [3]float64{55, 40000, all})
	// Building again finds nothing to do.
	again, err := s.BuildTopRemote(ctx, t0.Add(2*time.Hour), 5*time.Minute)
	must(t, err)
	eq(t, "rebuilt", again, 0)
}

func testRemoteLate(t *testing.T, newEngine NewEngine) {
	// 11:30 to 12:30: half in each hour.
	s := load(t, newEngine, peerFlow("198.51.100.8", t0.Add(-30*time.Minute), t0.Add(30*time.Minute), 1000))
	now := t0.Add(3 * time.Hour)
	_, err := s.BuildTopRemote(ctx, now, 5*time.Minute)
	must(t, err)
	hours := func() float64 {
		return sumColumn(t, flowdata.TableTopRemoteHour, rows(t, s, flowdata.TableTopRemoteHour, t0.Truncate(24*time.Hour)), "bytes_tx")
	}
	if !near(hours(), 1000) {
		t.Errorf("11:00 and 12:00 hold %v, want 500 each", hours())
	}
	// A late Flow for 12:00 marks that hour, and only that hour, to be built again.
	must(t, s.Write(ctx, []flow.Flow{peerFlow("198.51.100.8", t0.Add(5*time.Minute), t0.Add(5*time.Minute), 70)}))
	n, err := s.BuildTopRemote(ctx, now, 5*time.Minute)
	must(t, err)
	eq(t, "periods rebuilt", n, 1)
	if !near(hours(), 1070) {
		t.Errorf("after the late Flow %v, want 1070", hours())
	}
}

func testRemoteQueries(t *testing.T, newEngine NewEngine) {
	now := t0.Add(48 * time.Hour)
	var fs []flow.Flow
	// Two days ago and yesterday: an hour each. Today: the last few minutes.
	for _, when := range []time.Time{t0.Add(10 * time.Minute), t0.Add(24*time.Hour + 10*time.Minute), now.Add(-3 * time.Minute)} {
		fs = append(fs, peerFlow("198.51.100.8", when, when, 3000), peerFlow("198.51.100.1", when, when, 1000), peerFlow("198.51.100.1", when, when, 1000))
	}
	fs = append(fs, peerFlow("198.51.100.1", now.Add(-2*time.Minute), now.Add(-2*time.Minute), 10))
	fs = append(fs, instant(flow.DirectionInbound, "192.168.88.50", "198.51.100.8", 443, now.Add(-3*time.Minute), 400))
	fs = append(fs, internal(now.Add(-time.Minute), now.Add(-time.Minute), 99999))
	s := load(t, newEngine, fs...)
	_, err := s.BuildTopRemote(ctx, now, 5*time.Minute)
	must(t, err)

	// The last hour is answered exactly, from raw Flows.
	short, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now})
	must(t, err)
	var items [][5]any
	for _, it := range short.Items {
		items = append(items, [5]any{it.RemoteIP, it.TotalBytes, it.Flows, it.LocalHosts, it.SentBytes})
	}
	eq(t, "last hour", items, [][5]any{{"198.51.100.8", 3400.0, 2.0, 2, 3000.0}, {"198.51.100.1", 2010.0, 3.0, 1, 2010.0}})
	eq(t, "coverage", [3]any{short.Source, short.Approximate, short.TotalBytes}, [3]any{flowdata.SourceRaw, false, 5410.0})
	eq(t, "count", short.Count, 2)
	one, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now, Limit: 1})
	must(t, err)
	eq(t, "limit 1 keeps the count", [2]int{len(one.Items), one.Count}, [2]int{1, 2})
	byFlows, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now, Sort: flowdata.RemoteSortFlows})
	must(t, err)
	eq(t, "by Flows", byFlows.Items[0].RemoteIP, "198.51.100.1")

	// Three days: hourly lists, plus raw Flows for the hours not built yet.
	long, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: now, Now: now})
	must(t, err)
	eq(t, "three days", [4]any{long.Source, long.Approximate, long.TotalBytes, long.Items[0].Flows}, [4]any{flowdata.SourceHour, true, 15410.0, 4.0})
	if long.ListsFrom == nil {
		t.Error("no ListsFrom")
	}

	d, err := s.RemoteIP(ctx, addr("198.51.100.8"), flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: now, Now: now})
	must(t, err)
	eq(t, "detail", [4]any{d.SentBytes, d.ReceivedBytes, d.Flows, len(d.LocalHosts)}, [4]any{9000.0, 400.0, 4.0, 2})
	eq(t, "first Local Host", d.LocalHosts[0].Host, "192.168.88.44")
	unknown, err := s.RemoteIP(ctx, addr("198.51.100.99"), flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now})
	must(t, err)
	eq(t, "unknown Remote IP", [2]any{unknown.SentBytes + unknown.ReceivedBytes, len(unknown.LocalHosts)}, [2]any{0.0, 0})

	// Its raw Flows, newest first, with a limit.
	list, err := s.Flows(ctx, flowdata.FlowQuery{Remote: addr("198.51.100.1"), From: t0.Add(-time.Hour), To: now, Limit: 5})
	must(t, err)
	if len(list.Items) != 5 || list.Total != 7 || !list.Items[0].End.Equal(now.Add(-2*time.Minute)) || list.RawFrom == nil {
		t.Errorf("flows %+v", list)
	}
	// The Overview widget goes through Top.
	res, err := s.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopRemoteIPs, From: now.Add(-time.Hour), To: now})
	must(t, err)
	if len(res.Items) != 2 || res.Items[0].RemoteIP != "198.51.100.8" {
		t.Errorf("top %+v", res)
	}
}

func testRemoteSort(t *testing.T, newEngine NewEngine) {
	when := t0.Add(-10 * time.Minute)
	in := func(peer string, bytes uint64) flow.Flow {
		return instant(flow.DirectionInbound, "192.168.88.44", peer, 443, when, bytes)
	}
	other := instant(flow.DirectionOutbound, "192.168.88.50", "198.51.100.9", 443, when, 50)
	s := load(t, newEngine,
		peerFlow("198.51.100.1", when, when, 900),          // most sent
		in("198.51.100.8", 1000), in("198.51.100.8", 1000), // most received and total, two Flows
		peerFlow("198.51.100.9", when, when, 100), other, // two Local Hosts
	)
	order := func(q flowdata.RemoteQuery) []string {
		q.From, q.To, q.Now = t0.Add(-time.Hour), t0, t0
		res, err := s.TopRemoteIPs(ctx, q)
		must(t, err)
		var out []string
		for _, it := range res.Items {
			out = append(out, it.RemoteIP)
		}
		return out
	}
	for _, c := range []struct {
		q    flowdata.RemoteQuery
		want []string
	}{
		{flowdata.RemoteQuery{}, []string{"198.51.100.8", "198.51.100.1", "198.51.100.9"}},
		{flowdata.RemoteQuery{Sort: flowdata.RemoteSortSent}, []string{"198.51.100.1", "198.51.100.9", "198.51.100.8"}},
		{flowdata.RemoteQuery{Sort: flowdata.RemoteSortReceived}, []string{"198.51.100.8", "198.51.100.1", "198.51.100.9"}},
		{flowdata.RemoteQuery{Sort: flowdata.RemoteSortReceived, Asc: true}, []string{"198.51.100.1", "198.51.100.9", "198.51.100.8"}},
		{flowdata.RemoteQuery{Sort: flowdata.RemoteSortLocalHosts, Limit: 1}, []string{"198.51.100.9"}}, // the other two have one Local Host each: a tie
		{flowdata.RemoteQuery{Sort: flowdata.RemoteSortFlows, Limit: 1}, []string{"198.51.100.8"}},
	} {
		if got := order(c.q); !slices.Equal(got, c.want) {
			t.Errorf("%s asc=%v: %v, want %v", c.q.Sort, c.q.Asc, got, c.want)
		}
	}
	_, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: t0, Sort: "colour"})
	if !errors.Is(err, flowdata.ErrUnknownRemoteSort) {
		t.Errorf("unknown sort: %v", err)
	}
}

// Equal totals are ranked by address, smallest first, and a limit keeps the first.
func testRemoteTies(t *testing.T, newEngine NewEngine) {
	when := t0.Add(-10 * time.Minute)
	s := load(t, newEngine, peerFlow("198.51.100.3", when, when, 100), peerFlow("198.51.100.1", when, when, 100), peerFlow("198.51.100.2", when, when, 100))
	for limit, want := range map[int][]string{0: {"198.51.100.1", "198.51.100.2", "198.51.100.3"}, 2: {"198.51.100.1", "198.51.100.2"}} {
		res, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: t0, Now: t0, Limit: limit})
		must(t, err)
		var got []string
		for _, it := range res.Items {
			got = append(got, it.RemoteIP)
		}
		eq(t, fmt.Sprint("limit ", limit), got, want)
	}
}

func testRemoteLocalHosts(t *testing.T, newEngine NewEngine) {
	when := t0.Add(-30 * time.Minute)
	s := load(t, newEngine,
		instant(flow.DirectionOutbound, "192.168.88.5", "198.51.100.1", 443, when, 100),
		instant(flow.DirectionOutbound, "192.168.88.6", "198.51.100.2", 443, when, 200))
	for _, c := range []struct {
		hosts []string
		want  []string
		total float64
	}{{[]string{"192.168.88.5"}, []string{"198.51.100.1"}, 100}, {[]string{}, nil, 0}, {nil, []string{"198.51.100.2", "198.51.100.1"}, 300}} {
		res, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: t0, Now: t0, LocalHosts: c.hosts})
		must(t, err)
		var got []string
		for _, it := range res.Items {
			got = append(got, it.RemoteIP)
		}
		eq(t, fmt.Sprintf("hosts %v", c.hosts), [2]any{got, res.TotalBytes}, [2]any{c.want, c.total})
	}
}

func testRemoteSampled(t *testing.T, newEngine NewEngine) {
	sampled := peerFlow("198.51.100.1", t0, t0, 100_000)
	sampled.SamplingRate = 100
	s := load(t, newEngine, sampled, peerFlow("198.51.100.2", t0, t0, 500))
	q := flowdata.RemoteQuery{From: t0.Add(-30 * time.Minute), To: t0.Add(30 * time.Minute), Now: t0.Add(time.Hour)}
	raw, err := s.TopRemoteIPs(ctx, q)
	must(t, err)
	eq(t, "raw", [3]any{raw.Source, raw.EstimatedBytes, raw.Items[0].EstimatedBytes}, [3]any{flowdata.SourceRaw, 100_000.0, 100_000.0})
	_, err = s.BuildTopRemote(ctx, t0.Add(48*time.Hour), time.Minute)
	must(t, err)
	// More than a day long: answered from the lists.
	q.From, q.To, q.Now = t0.Add(-time.Hour), t0.Add(47*time.Hour), t0.Add(48*time.Hour)
	lists, err := s.TopRemoteIPs(ctx, q)
	must(t, err)
	eq(t, "lists", [3]any{lists.Source, lists.EstimatedBytes, lists.Items[0].EstimatedBytes}, [3]any{flowdata.SourceHour, 100_000.0, 100_000.0})
}

// Lists can't be cut, so an answer from them counts whole hours or days, and says which.
func testRemoteWholePeriods(t *testing.T, newEngine NewEngine) {
	day := t0.Truncate(24 * time.Hour)
	var fs []flow.Flow
	for m := range 24 * 60 { // 1,000 bytes a minute, all day
		when := day.Add(time.Duration(m) * time.Minute)
		fs = append(fs, peerFlow("198.51.100.8", when, when, 1000))
	}
	now := day.Add(10 * 24 * time.Hour)
	fs = append(fs, peerFlow("198.51.100.8", now.Add(-10*time.Minute), now.Add(-10*time.Minute), 7))
	s := load(t, newEngine, fs...)
	_, err := s.BuildTopRemote(ctx, now, 5*time.Minute)
	must(t, err)
	ask := func(what string, from, to, asOf, wantFrom, wantTo time.Time, src flowdata.Source, bytes float64) {
		t.Helper()
		q := flowdata.RemoteQuery{From: from, To: to, Now: asOf}
		list, err := s.TopRemoteIPs(ctx, q)
		must(t, err)
		d, err := s.RemoteIP(ctx, addr("198.51.100.8"), q)
		must(t, err)
		cov, err := s.RemoteCoverage(ctx, q)
		must(t, err)
		eq(t, what+": list", [2]any{list.Source, list.TotalBytes}, [2]any{src, bytes})
		eq(t, what+": detail", [2]any{d.Source, d.SentBytes}, [2]any{src, bytes})
		for of, c := range map[string]flowdata.Coverage{"list": list.Coverage, "detail": d.Coverage, "coverage": cov} {
			sameTime(t, what+": "+of+" from", c.From, wantFrom)
			sameTime(t, what+": "+of+" to", c.To, wantTo)
		}
		if src == flowdata.SourceRaw {
			return
		}
		// What it counts is what the Rollups hold for the time it names.
		tp := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: cov.From, To: cov.To})
		eq(t, what+": Rollups over the same time", tp.TotalBytes, bytes)
	}
	at := func(hour, minute int) time.Time { return day.Add(time.Duration(hour*60+minute) * time.Minute) }
	ask("raw", at(10, 55), at(11, 5), now, at(10, 55), at(11, 5), flowdata.SourceRaw, 10_000)
	drop(t, s, day, flowdata.TableFlows)
	later := day.Add(100 * 24 * time.Hour)
	ask("ten minutes over two hours", at(10, 55), at(11, 5), now, at(10, 0), at(12, 0), flowdata.SourceHour, 120_000)
	ask("a whole hour", at(10, 0), at(11, 0), now, at(10, 0), at(11, 0), flowdata.SourceHour, 60_000)
	ask("an hour from a day's list", at(10, 0), at(11, 0), later, day, day.Add(24*time.Hour), flowdata.SourceDay, 1_440_000)
	// The last hours have no list yet, so raw Flows count them to the minute.
	ask("up to now", at(10, 30), now, now, at(10, 0), now, flowdata.SourceHour, 14*60_000+7)
	// Nothing was counted before the first list.
	none, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: day.Add(-5 * time.Hour), To: day.Add(-4 * time.Hour), Now: now})
	must(t, err)
	eq(t, "before the first list", none.TotalBytes, 0.0)
}
