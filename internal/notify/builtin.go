package notify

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

// DNSBypassData is the data of a bypass Event.
type DNSBypassData struct {
	Device DeviceRef
	// Server is the DNS server's address.
	Server string
	// Protocol is "DNS" or "DNS over TLS".
	Protocol string
	Flows    int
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
			Body:  `{{.Device.Label}} appeared on your network{{if .Address}} with the address {{.Address}}{{end}}. First seen {{.Seen}}.`,
		},
		Sample: NewDeviceData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Vendor: "Example"}, Address: "192.0.2.10", Seen: "2026-12-07 09:30 UTC"},
		Link: func(d any) string {
			return devicePath(d.(NewDeviceData).Device.MAC)
		},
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
		Link:   func(any) string { return "/exporters" },
	}, {
		Kind: KindFlowsResumed, Label: "Flows resumed", Recovery: true, Priority: Normal, Tags: []string{"white_check_mark"},
		Message: MessageTemplate{
			Title: `Flows are arriving again`,
			Body:  `Flows from {{.Exporter}} arrived again after {{.Gap}}.`,
		},
		Sample: FlowsResumedData{Exporter: "192.0.2.1", Gap: "12 minutes"},
		Link:   func(any) string { return "/exporters" },
	}},
}

var sourceUnhealthyTemplate = RuleTemplate{
	ID:       TemplateSourceUnhealthy,
	Name:     "Data Source unhealthy or recovered",
	Sentence: "When a Data Source keeps failing, and again when it works.",
	Builtin:  true,
	Enabled:  true,
	Kinds: []EventKind{{
		Kind: KindSourceUnhealthy, Label: "Data Source unhealthy", Priority: High, Tags: []string{"warning"},
		Message: MessageTemplate{
			Title: `{{.Kind}} source "{{.Name}}" is failing`,
			Body:  `{{.Kind}} source "{{.Name}}" can't be read: {{.Error}}`,
		},
		Sample: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Error: "connection refused"},
		Link:   func(d any) string { return "/settings/sources/" + d.(SourceData).KindID },
	}, {
		Kind: KindSourceRecovered, Label: "Data Source recovered", Recovery: true, Priority: Normal, Tags: []string{"white_check_mark"},
		Message: MessageTemplate{
			Title: `{{.Kind}} source "{{.Name}}" works again`,
			Body:  `{{.Kind}} source "{{.Name}}" was failing for {{.Down}} and works again.`,
		},
		Sample: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Down: "12 minutes"},
		Link:   func(d any) string { return "/settings/sources/" + d.(SourceData).KindID },
	}},
}

var dnsBypassTemplate = RuleTemplate{
	ID:       TemplateDNSBypass,
	Name:     "DNS that bypasses AdGuard Home",
	Sentence: "When a Device sends DNS to a server other than your AdGuard Home.",
	Batch:    true,
	Builtin:  true,
	Enabled:  true,
	Kinds: []EventKind{{
		Kind: KindDNSBypass, Label: "DNS bypasses AdGuard Home", Priority: Normal, Tags: []string{"mag"},
		Message: MessageTemplate{
			Title: `{{.Device.Label}} bypasses AdGuard Home`,
			Body:  `{{.Device.Label}} sent {{.Protocol}} to {{.Server}} instead of AdGuard Home ({{.Flows}} {{if eq .Flows 1}}Flow{{else}}Flows{{end}}).`,
		},
		Sample: DNSBypassData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "Phone"}, Server: "198.51.100.53", Protocol: "DNS", Flows: 3},
		Link: func(d any) string {
			return devicePath(d.(DNSBypassData).Device.MAC)
		},
	}},
}
