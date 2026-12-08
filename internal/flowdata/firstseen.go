package flowdata

import (
	"time"
)

// SeenDimension is what a first-seen row is about.
type SeenDimension string

// The dimensions. The values are stored.
const (
	SeenASN         SeenDimension = "asn"
	SeenCountry     SeenDimension = "country"
	SeenDomain      SeenDimension = "domain"
	SeenInboundPort SeenDimension = "inbound_port"
)

// SeenSource is the set of Rollup tables first-seen is read from.
type SeenSource string

// The sources. Domain Rollups are kept apart from the others (ADR 0005).
const (
	SeenFromRollups SeenSource = "rollups"
	SeenFromDomains SeenSource = "domains"
	// SeenFromFlows reads raw Flows, for what Rollups can't say: which end's port is the
	// service. Only inbound_port comes from it, and only as far back as raw retention.
	SeenFromFlows SeenSource = "flows"
)

// Seen is one thing a Device did, in a range or in storage.
type Seen struct {
	// MAC is the Device, after merges. Router MACs and traffic without a MAC are left out.
	MAC       string
	Dimension SeenDimension
	// Value is the ASN number, the ISO country code, the Registrable Domain, or the
	// Service Port as "22/tcp".
	Value     string
	FirstSeen time.Time
	LastSeen  time.Time
}
