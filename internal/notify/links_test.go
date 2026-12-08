package notify

import (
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
		{"flows stopped", sampleEvent(KindFlowsStopped, FlowsStoppedData{From: "192.0.2.1"}), "/sources#exporter-192.0.2.1"},
		{"flows stopped, no Exporter known", sampleEvent(KindFlowsStopped, FlowsStoppedData{}), "/sources#exporters"},
		{"flows resumed", sampleEvent(KindFlowsResumed, FlowsResumedData{Exporter: "192.0.2.1"}), "/sources#exporter-192.0.2.1"},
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
