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
	// Path is the page, such as "/sources/exporters/192.0.2.1", without the Public URL.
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
	KindNewDevice: {"Device", func(ev Event) string { return devicePath(ev.Data.(NewDeviceData).Device.MAC) }},
	KindDNSBypass: {"Device", func(ev Event) string {
		if d := ev.Data.(DNSBypassData); d.Host != "" {
			return hostPath(d.Host)
		}
		return devicePath(ev.Data.(DNSBypassData).Device.MAC)
	}},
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

// linkLabel is what the link of an Event of this kind that leads to path is called. An Event
// about a Device can be about a Local Host without one instead.
func linkLabel(kind, path string) string {
	label := eventLinks[kind].Label
	if label == "Device" && strings.HasPrefix(path, "/hosts/") {
		return "Local Host"
	}
	return label
}

// LinkAccess says which optional links a reader may see. The API that builds Activity
// views fills it in from the user's permissions; messages use the zero value.
type LinkAccess struct {
	// SystemLogs adds "System logs around this time" (system:logs, Admins) to Data Source
	// health and collection Events.
	SystemLogs bool
	// Logs adds the Log lines from a Device, a Local Host or an Exporter around this time to
	// an Event about one (logs:read, with a Log Store).
	Logs bool
}

// SystemLogsLabel is the text of the link to System logs.
const SystemLogsLabel = "System logs around this time"

// How far before and after an Event the System logs and Logs links open.
const (
	aroundBefore = 10 * time.Minute
	aroundAfter  = 5 * time.Minute
)

// systemLogsKinds are the Events Flowmon's own logs may explain: a Data Source's health
// and Flow collection stopping or resuming.
var systemLogsKinds = map[string]bool{KindSourceUnhealthy: true, KindSourceRecovered: true, KindFlowsStopped: true, KindFlowsResumed: true}

// logSubjects are the pages an Event's own link opens that have Log lines of their own: the
// Logs filter the page's address fills in, and what the link calls it.
var logSubjects = []struct{ prefix, filter, noun string }{
	{"/devices/", "device", "Device"},
	{"/hosts/", "address", "host"},
	{"/sources/exporters/", "address", "Exporter"},
}

// logsLink is the Logs page on what an Event's own link opens, around the Event; false when
// that page has no Log lines of its own.
func logsLink(own string, at time.Time) (EventLink, bool) {
	path, _, _ := strings.Cut(own, "?")
	path, _, _ = strings.Cut(path, "#")
	for _, s := range logSubjects {
		rest, ok := strings.CutPrefix(path, s.prefix)
		if !ok {
			continue
		}
		value, err := url.PathUnescape(rest)
		if err != nil || value == "" || strings.Contains(value, "/") {
			return EventLink{}, false
		}
		return EventLink{"Log lines from this " + s.noun + " around this time",
			"/logs" + windowQuery(at.Add(-aroundBefore), at.Add(aroundAfter)) + "&" + url.Values{s.filter: {value}}.Encode()}, true
	}
	return EventLink{}, false
}

// moreLinks are the links an Event gets after its own, for what the reader may see. own is
// the path of its own link.
func moreLinks(kind string, at time.Time, own string, who LinkAccess) []EventLink {
	if at.IsZero() {
		return nil
	}
	var out []EventLink
	if l, ok := logsLink(own, at); ok && who.Logs {
		out = append(out, l)
	}
	if who.SystemLogs && systemLogsKinds[kind] {
		out = append(out, EventLink{SystemLogsLabel, "/settings/diagnostics" + windowQuery(at.Add(-aroundBefore), at.Add(aroundAfter))})
	}
	return out
}

// linksOf is every link of an Event, the first the one the message carries and the rest
// for readers who may see them, such as System logs around this time.
func linksOf(ev Event, who LinkAccess) []EventLink {
	var links []EventLink
	own := ""
	if spec, ok := eventLinks[ev.Kind]; ok {
		own = spec.Path(ev)
		links = append(links, EventLink{linkLabel(ev.Kind, own), own})
	}
	return append(links, moreLinks(ev.Kind, ev.Time, own, who)...)
}

// linkPath is the page an Event's messages open, "" when its kind has none. A message
// carries the first link only.
func linkPath(ev Event) string {
	if l := linksOf(ev, LinkAccess{}); len(l) > 0 {
		return l[0].Path
	}
	return ""
}

func hostPath(address string) string { return "/hosts/" + url.PathEscape(address) }

func exporterPath(address string) string {
	if address == "" {
		return "/sources#exporters"
	}
	return "/sources/exporters/" + url.PathEscape(address)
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
		return hostPath(t.Host) + q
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
