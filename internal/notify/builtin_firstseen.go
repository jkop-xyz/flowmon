package notify

import (
	"fmt"
	"strconv"
	"strings"
)

// The first-time Rule Templates (see detect_firstseen.go).
const (
	TemplateNewDestination = TemplateID("new_destination")
	TemplateNewDomain      = TemplateID("new_domain")
	TemplateNewInboundPort = TemplateID("new_inbound_port")
)

// Event kinds of the first-time templates.
const (
	KindNewDestination = "new_destination"
	KindNewDomain      = "new_domain"
	KindNewInboundPort = "new_inbound_port"
)

// maxListed is how many items a message lists before it says "and N more".
const maxListed = 10

// ASNRef is an ASN Owner in a message: its number and, when known, its name.
type ASNRef struct {
	ASN   uint32
	Owner string
}

func (a ASNRef) String() string {
	if a.Owner == "" {
		return "AS" + strconv.FormatUint(uint64(a.ASN), 10)
	}
	return fmt.Sprintf("%s (AS%d)", a.Owner, a.ASN)
}

// NewDestinationsData is the data of a new_destination Event: what one Device talked to
// for the first time, in one check.
type NewDestinationsData struct {
	Device    DeviceRef
	ASNs      []ASNRef
	Countries []string
}

// Summary says what is new: "3 new ASN Owners and a new country".
func (d NewDestinationsData) Summary() string {
	var parts []string
	if n := len(d.ASNs); n > 0 {
		parts = append(parts, countOf(n, "new ASN Owner", "new ASN Owners"))
	}
	if n := len(d.Countries); n > 0 {
		parts = append(parts, countOf(n, "new country", "new countries"))
	}
	return strings.Join(parts, " and ")
}

// Lines lists them, one per line, ASN Owners first.
func (d NewDestinationsData) Lines() []string {
	var items []string
	for _, a := range d.ASNs {
		items = append(items, a.String())
	}
	for _, c := range d.Countries {
		items = append(items, "Country "+c)
	}
	return capped(items)
}

// NewDomainsData is the data of a new_domain Event.
type NewDomainsData struct {
	Device  DeviceRef
	Domains []string
}

// Summary says what is new: "a new Registrable Domain".
func (d NewDomainsData) Summary() string {
	return countOf(len(d.Domains), "new Registrable Domain", "new Registrable Domains")
}

// Lines lists the domains.
func (d NewDomainsData) Lines() []string { return capped(d.Domains) }

// NewInboundPortsData is the data of a new_inbound_port Event.
type NewInboundPortsData struct {
	Device DeviceRef
	// Ports are Service Ports written as "22/tcp".
	Ports []string
}

// Summary says what is new: "2 new inbound Service Ports".
func (d NewInboundPortsData) Summary() string {
	return countOf(len(d.Ports), "new inbound Service Port", "new inbound Service Ports")
}

// Lines lists the ports.
func (d NewInboundPortsData) Lines() []string { return capped(d.Ports) }

func countOf(n int, one, many string) string {
	if n == 1 {
		return "a " + one
	}
	return strconv.Itoa(n) + " " + many
}

func capped(items []string) []string {
	if len(items) <= maxListed {
		return items
	}
	rest := len(items) - maxListed
	return append(items[:maxListed:maxListed], fmt.Sprintf("and %d more", rest))
}

const firstTimeBody = `{{.Device.Label}} did this for the first time:
{{range .Lines}}
- {{.}}{{end}}`

var newDestinationTemplate = RuleTemplate{
	ID:       TemplateNewDestination,
	Name:     "New ASN Owner or country",
	Sentence: "When a Device talks to an ASN Owner or a country it has never talked to before.",
	Batch:    true,
	Builtin:  true,
	Enabled:  false,
	Kinds: []EventKind{{
		Kind: KindNewDestination, Label: "New ASN Owner or country", Priority: Normal, Tags: []string{"earth_africa"},
		Message: MessageTemplate{
			Title: `{{.Device.Label}} talked to {{.Summary}}`,
			Body:  firstTimeBody,
		},
		Sample: NewDestinationsData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "Living room TV"},
			ASNs: []ASNRef{{ASN: 64500, Owner: "Example Networks"}, {ASN: 64501}}, Countries: []string{"NL"}},
		Link: func(d any) string { return devicePath(d.(NewDestinationsData).Device.MAC) },
	}},
}

var newDomainTemplate = RuleTemplate{
	ID:       TemplateNewDomain,
	Name:     "New Registrable Domain",
	Sentence: "When a Device uses a Registrable Domain it has never used before. Noisy for phones and laptops, so it starts off.",
	Batch:    true,
	Builtin:  true,
	Enabled:  false,
	Kinds: []EventKind{{
		Kind: KindNewDomain, Label: "New Registrable Domain", Priority: Low, Tags: []string{"globe_with_meridians"},
		Message: MessageTemplate{
			Title: `{{.Device.Label}} used {{.Summary}}`,
			Body:  firstTimeBody,
		},
		Sample: NewDomainsData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "Living room TV"}, Domains: []string{"example.net", "example.org"}},
		Link:   func(d any) string { return devicePath(d.(NewDomainsData).Device.MAC) },
	}},
}

var newInboundPortTemplate = RuleTemplate{
	ID:       TemplateNewInboundPort,
	Name:     "New inbound Service Port",
	Sentence: "When an internet host connects to a Device on a Service Port the Device has never received on before.",
	Batch:    true,
	Builtin:  true,
	Enabled:  false,
	Kinds: []EventKind{{
		Kind: KindNewInboundPort, Label: "New inbound Service Port", Priority: High, Tags: []string{"warning"},
		Message: MessageTemplate{
			Title: `{{.Device.Label}} received {{.Summary}}`,
			Body:  firstTimeBody,
		},
		Sample: NewInboundPortsData{Device: DeviceRef{MAC: "02:00:00:00:00:01", Name: "NAS"}, Ports: []string{"22/tcp", "8443/tcp"}},
		Link:   func(d any) string { return devicePath(d.(NewInboundPortsData).Device.MAC) },
	}},
}
