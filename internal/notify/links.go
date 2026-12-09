package notify

import (
	"net/url"
	"strings"
	"time"
)

// EventLink is where an Event leads: the Flowmon page of what caused it.
type EventLink struct {
	// Label says what the link opens: "Exporter".
	Label string `json:"label"`
	// Path is the page, such as "/sources#exporter-192.0.2.1", without the Public URL.
	Path string `json:"path"`
}

// linkSpec says where Events of one kind lead.
type linkSpec struct {
	Label string
	// Path is the page from the Event, never empty.
	Path func(ev Event) string
}

// eventLinks is the one place that decides where an Event leads, keyed by Event kind. The
// Activity tab and every message read it. A built-in kind without an entry fails
// TestEveryEventKindHasALink.
var eventLinks = map[string]linkSpec{
	KindNewDevice:       {"Device", func(ev Event) string { return devicePath(ev.Data.(NewDeviceData).Device.MAC) }},
	KindDNSBypass:       {"Device", func(ev Event) string { return devicePath(ev.Data.(DNSBypassData).Device.MAC) }},
	KindFlowsStopped:    {"Exporter", func(ev Event) string { return exporterPath(ev.Data.(FlowsStoppedData).From) }},
	KindFlowsResumed:    {"Exporter", func(ev Event) string { return exporterPath(ev.Data.(FlowsResumedData).Exporter) }},
	KindSourceUnhealthy: {"Data Source", func(ev Event) string { return sourcePath(ev.Data.(SourceData).KindID, ev.Subject) }},
	KindSourceRecovered: {"Data Source", func(ev Event) string { return sourcePath(ev.Data.(SourceData).KindID, ev.Subject) }},
	KindNewDestination: {"Device", func(ev Event) string {
		return devicePath(ev.Data.(NewDestinationsData).Device.MAC) + hourBefore(ev.Time)
	}},
	KindNewDomain: {"Device", func(ev Event) string { return devicePath(ev.Data.(NewDomainsData).Device.MAC) + hourBefore(ev.Time) }},
	KindNewInboundPort: {"Device", func(ev Event) string {
		return devicePath(ev.Data.(NewInboundPortsData).Device.MAC) + hourBefore(ev.Time)
	}},
	KindThreshold: {"At that time", thresholdPath},
	KindLogMatch:  {"Log lines", logPath},
}

// linksOf is every link of an Event, the first the one the message carries. Further ones
// for every kind, such as System logs around this time, are appended here.
func linksOf(ev Event) []EventLink {
	spec, ok := eventLinks[ev.Kind]
	if !ok {
		return nil
	}
	return []EventLink{{spec.Label, spec.Path(ev)}}
}

// linkPath is the page an Event's messages open, "" when its kind has none.
func linkPath(ev Event) string {
	if l := linksOf(ev); len(l) > 0 {
		return l[0].Path
	}
	return ""
}

func exporterPath(address string) string {
	if address == "" {
		return "/sources#exporters"
	}
	return "/sources#exporter-" + address
}

// sourcePath opens a Data Source in the section of its kind, with the source picked.
func sourcePath(kindID, source string) string {
	q := ""
	if source != "" {
		q = "?" + url.Values{kindID: {source}}.Encode()
	}
	return "/sources" + q + "#kind-" + kindID
}

const windowLayout = "2006-01-02T15:04:05Z"

func windowQuery(from, to time.Time) string {
	if from.IsZero() || to.IsZero() {
		return ""
	}
	return "?from=" + from.UTC().Format(windowLayout) + "&to=" + to.UTC().Format(windowLayout)
}

// hourBefore is the window query for the hour up to t.
func hourBefore(t time.Time) string { return windowQuery(t.Add(-time.Hour), t) }

// thresholdPath opens the subject of a threshold Rule on the window it measured: a
// Device, a Local Host, or the Overview for the whole network and the WAN line.
func thresholdPath(ev Event) string {
	t := ev.Data.(ThresholdData)
	q := windowQuery(t.From, t.To)
	switch {
	case t.Device.MAC != "":
		return devicePath(t.Device.MAC) + q
	case t.Host != "":
		return "/hosts/" + url.PathEscape(t.Host) + q
	}
	return "/" + q
}

// absoluteLink is the address a stored link opens: a path gets the Public URL, "" without
// one. Links stored before paths were kept are absolute already.
func (e *Engine) absoluteLink(stored string) string {
	if strings.HasPrefix(stored, "/") {
		return e.link(stored)
	}
	return stored
}

// pathOfLink is the page a stored link opens, without the Public URL it may carry.
func pathOfLink(stored string) string {
	if stored == "" || strings.HasPrefix(stored, "/") {
		return stored
	}
	u, err := url.Parse(stored)
	if err != nil {
		return ""
	}
	p := u.EscapedPath()
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		p += "#" + u.Fragment
	}
	return p
}
