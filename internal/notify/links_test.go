package notify

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func sampleEvent(kind string, data any) Event {
	return Event{Kind: kind, Subject: "subject-1", Time: time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC), Data: data}
}

// A built-in Event kind that has no link is a dead end in the Activity tab and in messages.
func TestEveryEventKindHasALink(t *testing.T) {
	for _, tpl := range templates {
		for _, k := range tpl.Kinds {
			spec, ok := eventLinks[k.Kind]
			if !ok || spec.Label == "" {
				t.Errorf("%s/%s has no entry in eventLinks", tpl.ID, k.Kind)
				continue
			}
			if p := linkPath(sampleEvent(k.Kind, k.Sample)); !strings.HasPrefix(p, "/") {
				t.Errorf("%s/%s link = %q, want a path", tpl.ID, k.Kind, p)
			}
		}
	}
}

func TestEventLinksLeadToTheCause(t *testing.T) {
	win := "?from=2026-12-07T08:30:00Z&to=2026-12-07T09:30:00Z"
	dev := DeviceRef{MAC: "02:00:00:00:00:01"}
	thr := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		ev   Event
		want string
	}{
		{"flows stopped", sampleEvent(KindFlowsStopped, FlowsStoppedData{From: "192.0.2.1"}), "/sources/exporters/192.0.2.1"},
		{"flows stopped, no Exporter known", sampleEvent(KindFlowsStopped, FlowsStoppedData{}), "/sources#exporters"},
		{"flows resumed", sampleEvent(KindFlowsResumed, FlowsResumedData{Exporter: "192.0.2.1"}), "/sources/exporters/192.0.2.1"},
		{"source unhealthy", sampleEvent(KindSourceUnhealthy, SourceData{KindID: "adguard"}), "/sources?adguard=subject-1#kind-adguard"},
		{"new device", sampleEvent(KindNewDevice, NewDeviceData{Device: dev}), "/devices/02:00:00:00:00:01"},
		{"first time", sampleEvent(KindNewDomain, NewDomainsData{Device: dev}), "/devices/02:00:00:00:00:01" + win},
		{"threshold on a Device", sampleEvent(KindThreshold, ThresholdData{Device: dev, From: thr.Add(-time.Hour), To: thr}), "/devices/02:00:00:00:00:01" + win},
		{"threshold on a Local Host", sampleEvent(KindThreshold, ThresholdData{Host: "192.0.2.10", From: thr.Add(-time.Hour), To: thr}), "/hosts/192.0.2.10" + win},
		{"line busy", sampleEvent(KindThreshold, ThresholdData{From: thr.Add(-time.Hour), To: thr}), "/" + win},
	} {
		if got := linkPath(c.ev); got != c.want {
			t.Errorf("%s: link = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestStoredLinks(t *testing.T) {
	e := &Engine{publicURL: func() string { return "https://flowmon.example/" }}
	for _, c := range []struct{ stored, abs, path string }{
		{"/sources#exporters", "https://flowmon.example/sources#exporters", "/sources#exporters"},
		{"https://old.example/devices/aa?from=1#x", "https://old.example/devices/aa?from=1#x", "/devices/aa?from=1#x"},
		{"", "", ""},
	} {
		if got := e.absoluteLink(c.stored); got != c.abs {
			t.Errorf("absoluteLink(%q) = %q, want %q", c.stored, got, c.abs)
		}
		if got := pathOfLink(c.stored); got != c.path {
			t.Errorf("pathOfLink(%q) = %q, want %q", c.stored, got, c.path)
		}
	}
}

// System logs around this time is for readers who hold system:logs, on Data Source health
// and collection Events. It follows the Event's own link; the message and the stored link
// carry the first only.
func TestSystemLogsLinkIsForAdminsAndAfterTheEventsOwn(t *testing.T) {
	ev := sampleEvent(KindFlowsStopped, FlowsStoppedData{})
	if l := linksOf(ev, LinkAccess{}); len(l) != 1 || l[0].Label != "Exporter" {
		t.Errorf("without access: %+v", l)
	}
	l := linksOf(ev, LinkAccess{SystemLogs: true})
	want := "/settings/diagnostics?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z"
	if len(l) != 2 || l[0].Label != "Exporter" || l[1].Label != SystemLogsLabel || l[1].Path != want {
		t.Errorf("with access: %+v, want the Exporter link then %s", l, want)
	}
	if got := linkPath(ev); got != "/sources#exporters" {
		t.Errorf("a message's link = %q, want the first link only", got)
	}
}

// An Event about a Device, a Local Host or an Exporter links to its Log lines around the
// Event, for readers of Logs; System logs is for health and collection Events only.
func TestMoreLinksFollowTheEventsSubject(t *testing.T) {
	dev := DeviceRef{MAC: "02:00:00:00:00:01"}
	thr := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	win := "/logs?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z&"
	sys := SystemLogsLabel
	for _, c := range []struct {
		name string
		ev   Event
		want []string // label then path of each link after the Event's own
	}{
		{"new device", sampleEvent(KindNewDevice, NewDeviceData{Device: dev}),
			[]string{"Log lines from this Device around this time", win + "device=02%3A00%3A00%3A00%3A00%3A01"}},
		{"first time", sampleEvent(KindNewDomain, NewDomainsData{Device: dev}),
			[]string{"Log lines from this Device around this time", win + "device=02%3A00%3A00%3A00%3A00%3A01"}},
		{"threshold on a Local Host", sampleEvent(KindThreshold, ThresholdData{Host: "192.0.2.10", From: thr.Add(-time.Hour), To: thr}),
			[]string{"Log lines from this host around this time", win + "address=192.0.2.10"}},
		{"flows stopped", sampleEvent(KindFlowsStopped, FlowsStoppedData{From: "192.0.2.1"}),
			[]string{"Log lines from this Exporter around this time", win + "address=192.0.2.1", sys, "/settings/diagnostics?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z"}},
		{"source unhealthy", sampleEvent(KindSourceUnhealthy, SourceData{KindID: "adguard"}),
			[]string{sys, "/settings/diagnostics?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z"}},
		{"line busy", sampleEvent(KindThreshold, ThresholdData{From: thr.Add(-time.Hour), To: thr}), nil},
		{"log match", sampleEvent(KindLogMatch, LogMatchData{}), nil},
	} {
		var got []string
		for _, l := range linksOf(c.ev, LinkAccess{SystemLogs: true, Logs: true})[1:] {
			got = append(got, l.Label, l.Path)
		}
		if strings.Join(got, " | ") != strings.Join(c.want, " | ") {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, c.want)
		}
		if more := linksOf(c.ev, LinkAccess{SystemLogs: true}); slices.ContainsFunc(more, func(l EventLink) bool { return strings.HasPrefix(l.Path, "/logs?from") }) {
			t.Errorf("%s: a Logs link without logs:read: %v", c.name, more)
		}
	}
}

func TestActivityViewsGetMoreLinksByAccess(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	mac := "aa:bb:cc:00:00:01"
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: mac, Data: NewDeviceData{Device: DeviceRef{MAC: mac}, Seen: "now"}}); err != nil {
		t.Fatal(err)
	}
	for who, access := range map[string]LinkAccess{"viewer": {}, "admin without a Log Store": {SystemLogs: true}, "operator": {Logs: true}} {
		page, err := r.eng.Events(ctx, EventQuery{Limit: 10}, access)
		if err != nil || len(page.Events) != 1 {
			t.Fatalf("%s: %v %d", who, err, len(page.Events))
		}
		ev := page.Events[0]
		if ev.Link == nil || ev.Link.Path != "/devices/"+mac {
			t.Errorf("%s: the stored link changed: %+v", who, ev.Link)
		}
		logs := len(ev.MoreLinks) == 1 && ev.MoreLinks[0].Label == "Log lines from this Device around this time" &&
			strings.HasSuffix(ev.MoreLinks[0].Path, "&device=aa%3Abb%3Acc%3A00%3A00%3A01")
		if logs != access.Logs || (!access.Logs && len(ev.MoreLinks) > 0) {
			t.Errorf("%s: more links %+v", who, ev.MoreLinks)
		}
	}
}
