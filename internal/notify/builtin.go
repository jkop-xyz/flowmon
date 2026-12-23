package notify

import (
	"strconv"
	"strings"
)

// The built-in Rule Templates. A built-in Rule is the only one of its template, so its
// id is the template's.
const (
	TemplateNewDevice       = TemplateID("new_device")
	TemplateFlowsStopped    = TemplateID("flows_stopped")
	TemplateSourceUnhealthy = TemplateID("source_unhealthy")
	TemplateDNSBypass       = TemplateID("dns_bypass")
)

// Event kinds of the built-in templates.
const (
	KindNewDevice       = "new_device"
	KindFlowsStopped    = "stopped"
	KindFlowsResumed    = "resumed"
	KindSourceUnhealthy = "unhealthy"
	KindSourceRecovered = "recovered"
	KindDNSBypass       = "bypass"
)

// CollectionSubject is the subject of Events about Flows arriving at all.
const CollectionSubject = "collection"

// DeviceRef names a Device in a message: by its name, else its vendor and MAC.
type DeviceRef struct {
	MAC    string
	Name   string
	Vendor string
}

// Label is what a message calls the Device.
func (d DeviceRef) Label() string {
	switch {
	case d.Name != "":
		return d.Name
	case d.Vendor != "":
		return d.Vendor + " " + d.MAC
	}
	return d.MAC
}

// NewDeviceData is the data of a new_device Event.
type NewDeviceData struct {
	Device DeviceRef
	// Address is the address the Device used first, "" when unknown.
	Address string
	// Seen is when it was first seen, such as "2026-12-07 09:30 UTC".
	Seen string
}

// FlowsStoppedData is the data of a stopped Event.
type FlowsStoppedData struct {
	// Quiet is how long no Flows arrived, such as "10 minutes".
	Quiet string
	// Last is when the last Flow arrived, "" when none since Flowmon started.
	Last string
	// From is the Exporter that sent it.
	From string
}

// FlowsResumedData is the data of a resumed Event.
type FlowsResumedData struct {
	// Exporter is the Exporter whose Flows arrived again.
	Exporter string
	// Gap is how long no Flows arrived, such as "12 minutes".
	Gap string
}

// SourceData is the data of an unhealthy or recovered Event.
type SourceData struct {
	// Name is the Data Source's name, Kind what it is ("AdGuard Home").
	Name string
	Kind string
	// KindID is the kind's name in storage ("adguard"), for the link.
	KindID string
	// Error is the last error, for an unhealthy Event.
	Error string
	// Down is how long it failed, for a recovered Event.
	Down string
}

// DNSBypassData is the data of a bypass Event: the servers one Local Host sent DNS to
// instead of AdGuard Home.
type DNSBypassData struct {
	// Device is whose bypass it is. For a Local Host without a known MAC it has only a
	// name, the address.
	Device DeviceRef
	// Host is the address of a Local Host without a known MAC, "" for a Device.
	Host string
	// Server is the address of the busiest of Servers.
	Server string
	// Servers are the servers the Event is about, busiest first: the ones that are new, or
	// for an Ongoing Event the ones used since the last Event.
	Servers []string
	// More says that there were more servers than Servers lists.
	More bool
	// Protocol is "DNS" or "DNS over TLS".
	Protocol string
	// Flows is how many Flows went to Servers in the last 15 minutes; 0 for an Ongoing
	// Event, which is about a day.
	Flows int
	// Ongoing says that the bypass was reported before and goes on.
	Ongoing bool
	// Since is when the bypass began, as an RFC 3339 time; "" when that isn't known.
	Since string
}

// Target is the server's address, or how many servers there are: "15 servers".
func (d DNSBypassData) Target() string {
	n := len(d.Servers)
	switch {
	case d.More:
		return "more than " + strconv.Itoa(n) + " servers"
	case n > 1:
		return strconv.Itoa(n) + " servers"
	}
	return d.Server
}

// List names several servers: "198.51.100.1, 198.51.100.2 and 5 more"; "" for one.
func (d DNSBypassData) List() string {
	n := len(d.Servers)
	if n <= 1 && !d.More {
		return ""
	}
	named := strings.Join(d.Servers[:min(n, maxListed)], ", ")
	switch {
	case d.More:
		return named + " and more"
	case n > maxListed:
		return named + " and " + strconv.Itoa(n-maxListed) + " more"
	}
	return named
}

func devicePath(mac string) string { return "/devices/" + mac }

var newDeviceTemplate = RuleTemplate{
	ID:       TemplateNewDevice,
	Name:     "New Device",
	Sentence: "When a Device shows up that Flowmon hasn't seen before.",
	Builtin:  true,
	Enabled:  true,
	Kinds: []EventKind{{
		Kind: KindNewDevice, Label: "New Device", Priority: Normal, Tags: []string{"new"},
		Message: MessageTemplate{
			Title: `New Device: {{.Device.Label}}`,
			Body:  `{{md .Device.Label}} appeared on your network{{if .Address}} with the address {{.Address}}{{end}}. First seen {{.Seen}}.`,
		},
		Sample: NewDeviceData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Vendor: "Example"}, Address: "192.0.2.10", Seen: "2026-12-07 09:30 UTC"},
	}},
}

var flowsStoppedTemplate = RuleTemplate{
	ID:       TemplateFlowsStopped,
	Name:     "Flows stopped or resumed",
	Sentence: "When no Flows arrive from your Exporters, and again when they come back.",
	Builtin:  true,
	Enabled:  true,
	Kinds: []EventKind{{
		Kind: KindFlowsStopped, Label: "Flows stopped", Priority: High, Tags: []string{"warning"},
		Message: MessageTemplate{
			Title: `Flows stopped arriving`,
			Body: `No Flows have arrived for {{.Quiet}}.{{if .Last}} The last one came from {{.From}} at {{.Last}}.{{end}}` +
				"\n\nCheck that the Exporter is still sending IPFIX to Flowmon.",
		},
		Sample: FlowsStoppedData{Quiet: "10 minutes", Last: "2026-12-07 09:30 UTC", From: "192.0.2.1"},
	}, {
		Kind: KindFlowsResumed, Label: "Flows resumed", Recovery: true, Priority: Normal, Tags: []string{"white_check_mark"},
		Message: MessageTemplate{
			Title: `Flows are arriving again`,
			Body:  `Flows from {{.Exporter}} arrived again after {{.Gap}}.`,
		},
		Sample: FlowsResumedData{Exporter: "192.0.2.1", Gap: "12 minutes"},
	}},
}

var sourceUnhealthyTemplate = RuleTemplate{
	ID:       TemplateSourceUnhealthy,
	Name:     "Data Source failing or recovered",
	Sentence: "When a Data Source keeps failing, and again when it is healthy.",
	Builtin:  true,
	Enabled:  true,
	Kinds: []EventKind{{
		Kind: KindSourceUnhealthy, Label: "Data Source failing", Priority: High, Tags: []string{"warning"},
		Message: MessageTemplate{
			Title: `{{.Kind}} source "{{.Name}}" is failing`,
			Body:  `{{md .Kind}} source "{{md .Name}}" can't be read: {{md .Error}}`,
		},
		Sample: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Error: "connection refused"},
	}, {
		Kind: KindSourceRecovered, Label: "Data Source recovered", Recovery: true, Priority: Normal, Tags: []string{"white_check_mark"},
		Message: MessageTemplate{
			Title: `{{.Kind}} source "{{.Name}}" is healthy again`,
			Body:  `{{md .Kind}} source "{{md .Name}}" was failing for {{.Down}} and is healthy again.`,
		},
		Sample: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Down: "12 minutes"},
	}},
}

var dnsBypassTemplate = RuleTemplate{
	ID:       TemplateDNSBypass,
	Name:     "DNS that bypasses AdGuard Home",
	Sentence: "When a Device or other Local Host sends DNS to a server other than your AdGuard Home.",
	Batch:    true,
	Builtin:  true,
	Enabled:  true,
	Kinds: []EventKind{{
		Kind: KindDNSBypass, Label: "DNS bypasses AdGuard Home", Priority: Normal, Tags: []string{"mag"},
		Message: MessageTemplate{
			Title: `{{.Device.Label}} {{if .Ongoing}}still {{end}}bypasses AdGuard Home`,
			Body: `{{md .Device.Label}} {{if .Ongoing}}still sends{{else}}sent{{end}} {{.Protocol}} to {{.Target}} instead of AdGuard Home` +
				`{{if not .Ongoing}} ({{.Flows}} {{if eq .Flows 1}}Flow{{else}}Flows{{end}}){{else if .Since}}, since {{time .Since}}{{end}}{{with .List}}: {{.}}{{end}}.`,
		},
		Sample: DNSBypassData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "Phone"}, Server: "198.51.100.53",
			Servers: []string{"198.51.100.53"}, Protocol: "DNS", Flows: 3, Since: "2026-12-07T09:30:00Z"},
	}},
}
