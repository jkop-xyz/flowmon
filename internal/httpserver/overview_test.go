package httpserver

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/interfaces"
	"github.com/jkop-xyz/flowmon/internal/routeros"
)

type fakeUsage struct{ from, to time.Time }

func (f *fakeUsage) UsageNow(_ context.Context, from, to time.Time, _ []netip.Prefix, _ int, _ flowdata.Devices) (flowdata.NowResult, error) {
	f.from, f.to = from, to
	return flowdata.NowResult{Devices: []flowdata.NowDevice{{MAC: "3c:5a:b4:00:00:44", Host: "192.168.88.44", InBps: 2e6}}, Domains: []flowdata.NowDomain{}}, nil
}

// wanInterfaces are WAN Interfaces of these names, numbered from 1.
func wanInterfaces(names ...string) []interfaces.Interface {
	var out []interfaces.Interface
	for i, name := range names {
		out = append(out, interfaces.Interface{Index: uint32(i + 1), Name: name, Role: interfaces.RoleWAN})
	}
	return out
}

func TestOverviewEndpoints(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	sources := fakeSourceList{
		{Source: datasource.Source{ID: "sw1", Kind: "snmp", Name: "Router", Enabled: true, Settings: datasource.Settings{"address": "192.168.88.1"}},
			Health: datasource.Health{State: datasource.StateOK}},
		{Source: datasource.Source{ID: "ag", Kind: "adguard", Name: "AdGuard", Enabled: true}},
	}
	usage := &fakeUsage{}
	h := New(Options{UI: builtUI, Now: func() time.Time { return now }, Sources: sources, InterfaceCounters: fakeInterfaces{now}, Usage: usage,
		SNMP: &SNMPOptions{WAN: func(a netip.Addr) []interfaces.Interface {
			if a == netip.MustParseAddr("192.168.88.1") {
				return wanInterfaces("ether1")
			}
			return nil
		}}})
	body := get(t, h, "/api/overview/network?from=2026-11-25T11:00:00Z&to=2026-11-25T12:00:00Z").Body.String()
	for _, want := range []string{
		`"interfaces":[{"source":"sw1","sourceName":"Router","ifIndex":1,"name":"ether1","speed":1000000000}]`,
		`"now":{"t":"2026-11-25T11:59:00Z","inBps":250000000,"outBps":20000000,"inBytes":0,"outBytes":0}`,
		`"line":{"downBps":1000000000,"upBps":1000000000,"fromSetting":false}`,
		`"restarts":["2026-11-25T11:30:00Z"]`,
		`"cpu":12.5`,
		`"problems":[{"source":"sw1","sourceName":"Router","ifIndex":1,"name":"ether1","alias":"WAN","down":false,"errors":3,"discards":0}]`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("network lacks %s: %s", want, body)
		}
	}
	if strings.Contains(body, `"name":"AdGuard"`) {
		t.Error("a DNS source listed as a device")
	}
	rec := get(t, h, "/api/overview/now")
	if !strings.Contains(rec.Body.String(), `"inBps":2000000`) || usage.to.Sub(usage.from) != NowWindow || !usage.to.Equal(now) {
		t.Errorf("now: %s, window %v–%v", rec.Body, usage.from, usage.to)
	}
	// Without SNMP, there is no WAN load and no devices: the Overview shows Flows.
	body = get(t, New(Options{UI: builtUI}), "/api/overview/network").Body.String()
	if !strings.Contains(body, `"wan":null`) || !strings.Contains(body, `"devices":[]`) {
		t.Errorf("without SNMP: %s", body)
	}
}

// seriesInterfaces serves a known counter series for the WAN interface.
type seriesInterfaces struct{ fakeInterfaces }

func (f seriesInterfaces) InterfaceSeries(_ context.Context, _ string, _ uint32, from, to time.Time) ([]flowdata.InterfacePoint, time.Duration, error) {
	return []flowdata.InterfacePoint{
		{T: f.now.Add(-2 * time.Minute), InBps: 80, OutBps: 16, InOctets: 600, OutOctets: 120, Coverage: 1},
		{T: f.now.Add(-time.Minute), InBps: 160, OutBps: 32, InOctets: 600, OutOctets: 120, Coverage: 0.5},
	}, time.Duration(seriesStep(from, to)) * time.Second, nil
}

func TestWANLoadTotals(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	sources := fakeSourceList{{Source: datasource.Source{ID: "sw1", Kind: "snmp", Name: "Router", Enabled: true, Settings: datasource.Settings{"address": "192.168.88.1"}}}}
	h := New(Options{UI: builtUI, Now: func() time.Time { return now }, Sources: sources, InterfaceCounters: seriesInterfaces{fakeInterfaces{now}},
		SNMP: &SNMPOptions{WAN: func(netip.Addr) []interfaces.Interface { return wanInterfaces("ether1") }}})
	body := get(t, h, "/api/overview/network?from=2026-11-25T11:00:00Z&to=2026-11-25T12:00:00Z").Body.String()
	// 600+600 octets in, 120+120 out; polling covered 60s + 30s.
	if want := `"total":{"inBytes":1200,"outBytes":240,"seconds":90}`; !strings.Contains(body, want) {
		t.Errorf("network lacks %s: %s", want, body)
	}
	for _, want := range []string{`"inBps":80,"outBps":16,"inBytes":600,"outBytes":120`, `"inBps":160,"outBps":32,"inBytes":600,"outBytes":120`} {
		if !strings.Contains(body, want) {
			t.Errorf("network lacks point %s: %s", want, body)
		}
	}
	// A bucket that two WAN interfaces share sums both.
	both := New(Options{UI: builtUI, Now: func() time.Time { return now }, Sources: sources, InterfaceCounters: seriesInterfaces{fakeInterfaces{now}},
		SNMP: &SNMPOptions{WAN: func(netip.Addr) []interfaces.Interface { return wanInterfaces("ether1", "ether2") }}})
	body = get(t, both, "/api/overview/network?from=2026-11-25T11:00:00Z&to=2026-11-25T12:00:00Z").Body.String()
	if want := `"inBps":160,"outBps":32,"inBytes":1200,"outBytes":240`; !strings.Contains(body, want) {
		t.Errorf("two interfaces: network lacks %s: %s", want, body)
	}
}

// fakeMikroTik knows two channels and one notice; err makes it unreachable.
type fakeMikroTik struct{ err error }

func (f fakeMikroTik) Latest(_ context.Context, _, channel string) (routeros.Release, error) {
	v := map[string]string{"stable": "7.25.2", "long-term": "7.24.5"}[channel]
	return routeros.Release{Version: v, Released: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
		Changelog: "https://upgrade.example/routeros/" + v + "/CHANGELOG"}, f.err
}

func (f fakeMikroTik) Released(_ context.Context, v string) (routeros.Release, error) {
	return routeros.Release{Version: v, Released: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)}, f.err
}

func (f fakeMikroTik) Notices(context.Context) ([]routeros.Notice, error) {
	return []routeros.Notice{{Title: "CVE-2026-00002", Link: "https://mikrotik.example/cve-2026-00002/",
		Published: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC), Summary: "A flaw."}}, f.err
}

func TestOverviewRouterOS(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	router := func(channel string) fakeSourceList {
		s := datasource.Settings{"address": "192.168.88.1"}
		if channel != "" {
			s["update_channel"] = channel
		}
		return fakeSourceList{
			{Source: datasource.Source{ID: "sw1", Kind: "snmp", Name: "Router", Enabled: true, Settings: s}},
			{Source: datasource.Source{ID: "sw2", Kind: "snmp", Name: "Switch", Enabled: true}}, // says nothing of its software
		}
	}
	for _, c := range []struct {
		name     string
		sources  fakeSourceList
		mikrotik RouterOSInfo
		want     []string
	}{
		{"a source saved before the channel setting checks stable", router(""), fakeMikroTik{}, []string{
			`"version":"7.24.5","board":"RB5009UG+S+","firmware":"7.20.4","firmwareUpgrade":"7.24.5"`,
			`"released":"2026-09-30T00:00:00Z","channel":"stable"`,
			`"latest":{"version":"7.25.2","released":"2026-11-20T00:00:00Z","changelog":"https://upgrade.example/routeros/7.25.2/CHANGELOG"},"updateAvailable":true`,
			`"notices":[{"title":"CVE-2026-00002","link":"https://mikrotik.example/cve-2026-00002/","published":"2026-11-03T00:00:00Z","summary":"A flaw."}]`,
		}},
		{"up to date on long-term", router("long-term"), fakeMikroTik{}, []string{`"channel":"long-term"`, `"updateAvailable":false`}},
		{"MikroTik unreachable", router(""), fakeMikroTik{errors.New("no route")}, []string{
			`"latestError":"no route","updateAvailable":false`, `"notices":[]`, `"noticesError":"no route"`}},
		{"without MikroTik", router(""), nil, []string{`"version":"7.24.5"`, `"updateAvailable":false`, `"notices":[]`}},
	} {
		h := New(Options{UI: builtUI, Now: func() time.Time { return now }, Sources: c.sources, InterfaceCounters: fakeInterfaces{now}, RouterOS: c.mikrotik})
		body := get(t, h, "/api/overview/routeros").Body.String()
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: lacks %s: %s", c.name, w, body)
			}
		}
		if strings.Contains(body, `"Switch"`) {
			t.Errorf("%s: a device without software listed: %s", c.name, body)
		}
	}
	if body := get(t, New(Options{UI: builtUI}), "/api/overview/routeros").Body.String(); !strings.Contains(body, `"devices":[]`) {
		t.Errorf("without SNMP: %s", body)
	}
}

// byExporterFlows answers Bandwidth per Exporter, in the step the query asks for.
type byExporterFlows struct {
	fakeFlows
	rates map[netip.Addr]flowdata.BandwidthPoint
	err   error
}

func (f *byExporterFlows) Bandwidth(_ context.Context, q flowdata.BandwidthQuery) (flowdata.BandwidthResult, error) {
	if f.err != nil {
		return flowdata.BandwidthResult{}, f.err
	}
	step := flowdata.StepFor(q.To.Sub(q.From), q.MaxPoints)
	var pts []flowdata.BandwidthPoint
	for _, off := range []time.Duration{-3 * time.Minute, -2 * time.Minute, -time.Minute} { // the first has no SNMP point
		p := f.rates[q.Exporter]
		p.Time = q.To.Add(off).Truncate(time.Minute)
		pts = append(pts, p)
	}
	return flowdata.BandwidthResult{From: q.From, To: q.To, Step: step, StepS: step.Seconds(), Points: pts}, nil
}

func TestWANLoadFlowCoverage(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	router, other := netip.MustParseAddr("192.168.88.1"), netip.MustParseAddr("192.168.88.2")
	sources := fakeSourceList{
		{Source: datasource.Source{ID: "sw1", Kind: "snmp", Name: "Router", Enabled: true, Settings: datasource.Settings{"address": router.String()}}},
		{Source: datasource.Source{ID: "sw2", Kind: "snmp", Name: "Switch", Enabled: true, Settings: datasource.Settings{"address": other.String()}}},
	}
	flows := &byExporterFlows{rates: map[netip.Addr]flowdata.BandwidthPoint{
		router: {InboundBps: 70, OutboundBps: 10}, other: {InboundBps: 9000, OutboundBps: 9000}}}
	opts := Options{UI: builtUI, Now: func() time.Time { return now }, Sources: sources, InterfaceCounters: seriesInterfaces{fakeInterfaces{now}}, Flows: flows,
		SNMP: &SNMPOptions{WAN: func(a netip.Addr) []interfaces.Interface {
			if a == router {
				return wanInterfaces("ether1")
			}
			return nil
		}}}
	const url = "/api/overview/network?from=2026-11-25T11:00:00Z&to=2026-11-25T12:00:00Z"
	body := get(t, New(opts), url).Body.String()
	// The point at 11:58 gets the router's rates only; Flows' 11:57 bucket has no SNMP point.
	if want := `"inBps":80,"outBps":16,"inBytes":600,"outBytes":120,"flowInBps":70,"flowOutBps":10`; !strings.Contains(body, want) ||
		strings.Contains(body, "9000") || !strings.Contains(body, `"flows":true`) || !strings.Contains(body, `"flowsIncompleteFrom"`) || strings.Count(body, `"flowInBps"`) != 2 {
		t.Errorf("coverage: %s", body)
	}
	// 11:59 was half polled, so its counter rates are over 30 s; Flows' are put over the same.
	if want := `"inBps":160,"outBps":32,"inBytes":600,"outBytes":120,"flowInBps":140,"flowOutBps":20`; !strings.Contains(body, want) {
		t.Errorf("half-polled step: %s", body)
	}
	if !strings.Contains(body, `"exporters":["192.168.88.1"]`) {
		t.Errorf("WAN exporters: %s", body)
	}
	// Once that step is past, its gap was SNMP's alone: Flows are left as they are.
	later := opts
	later.Now = func() time.Time { return now.Add(10 * time.Minute) }
	if body := get(t, New(later), url).Body.String(); !strings.Contains(body, `"flowInBps":70,"flowOutBps":10`) || strings.Contains(body, `"flowInBps":140`) {
		t.Errorf("past half-polled step: %s", body)
	}

	// A range Flows rejects, or one it cannot answer in the SNMP step, leaves coverage off.
	flows.err = flowdata.ErrInvalidRange
	if body := get(t, New(opts), url).Body.String(); !strings.Contains(body, `"flows":false`) || strings.Contains(body, "flowInBps") {
		t.Errorf("rejected range: %s", body)
	}
	flows.err = nil
	if body := get(t, New(opts), "/api/overview/network?from=2026-11-25T11:59:10Z&to=2026-11-25T11:59:50Z").Body.String(); !strings.Contains(body, `"flows":false`) {
		t.Errorf("40s range: %s", body)
	}
	flows.err = errors.New("disk")
	if rec := get(t, New(opts), url); rec.Code != 500 {
		t.Errorf("other errors fail: %d", rec.Code)
	}
}

// Flows' buckets are the SNMP points' only when Bandwidth picks the SNMP step.
func TestFlowStepMatchesSNMPStep(t *testing.T) {
	to := time.Date(2026, 11, 25, 12, 0, 37, 0, time.UTC)
	for _, rng := range []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour, 23*time.Hour + 59*time.Minute,
		24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour, 365 * 24 * time.Hour} {
		from := to.Add(-rng)
		want := time.Duration(seriesStep(from, to)) * time.Second
		if got := flowdata.StepFor(rng, flowMaxPoints(from, to, want)); got != want {
			t.Errorf("%v: Flows step %v, SNMP step %v", rng, got, want)
		}
	}
}

// peakInterfaces adds a busiest minute to the hour points seriesInterfaces serves.
type peakInterfaces struct{ seriesInterfaces }

func (f peakInterfaces) InterfacePeaks(_ context.Context, ifaces []flowdata.InterfaceRef, _, _ time.Time, step time.Duration) ([]flowdata.InterfacePeak, error) {
	if step != time.Hour || len(ifaces) != 2 {
		return nil, errors.New("want both WAN interfaces over hour steps")
	}
	return []flowdata.InterfacePeak{{T: f.now.Add(-time.Minute), InBps: 220, OutBps: 44}}, nil
}

func TestWANLoadPeaks(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	sources := fakeSourceList{{Source: datasource.Source{ID: "sw1", Kind: "snmp", Name: "Router", Enabled: true, Settings: datasource.Settings{"address": "192.168.88.1"}}}}
	h := New(Options{UI: builtUI, Now: func() time.Time { return now }, Sources: sources, InterfaceCounters: peakInterfaces{seriesInterfaces{fakeInterfaces{now}}},
		SNMP: &SNMPOptions{WAN: func(netip.Addr) []interfaces.Interface { return wanInterfaces("ether1", "ether2") }}})
	// Hour steps carry the busiest minute, on the point they match only.
	body := get(t, h, "/api/overview/network?from=2026-11-24T12:00:00Z&to=2026-11-25T12:00:00Z").Body.String()
	if want := `"peakInBps":220,"peakOutBps":44`; strings.Count(body, want) != 1 {
		t.Errorf("want one point with %s: %s", want, body)
	}
	// Minute steps and the now object have none.
	body = get(t, h, "/api/overview/network?from=2026-11-25T11:00:00Z&to=2026-11-25T12:00:00Z").Body.String()
	if strings.Contains(body, "peak") {
		t.Errorf("minute steps carry peaks: %s", body)
	}
}
