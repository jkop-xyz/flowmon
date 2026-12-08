package flowdata

import (
	"net/netip"
	"time"
)

// HostQuery asks about one Local Host: an address, or a prefix whose addresses count as
// one Local Host.
type HostQuery struct {
	Host netip.Prefix
	// MAC, when set, asks about a Device instead: the addresses it used in the range,
	// with all their traffic. Host is then ignored.
	MAC string
	// MACs are the MACs merged into MAC, which count as that Device. The caller reads them from the Flow Store's state.
	MACs     []string
	From, To time.Time
	Exporter netip.Addr
	// HostGroups are Host Labels' prefixes, as in TopQuery. They group Local Peers, and
	// when Host is one of them, only the addresses that count towards it are included.
	HostGroups []netip.Prefix
	// MaxPoints bounds the traffic series; 0 means 300.
	MaxPoints int
	// Limit bounds each ranked list; 0 means 20.
	Limit int
}

// HostPoint is one time bucket of a Local Host's traffic, in bits per second.
type HostPoint struct {
	Time        time.Time `json:"t"`
	ReceivedBps float64   `json:"receivedBps"`
	SentBps     float64   `json:"sentBps"`
	// EstimatedBps is the part of both scaled up from sampled Flows.
	EstimatedBps float64 `json:"estimatedBps,omitempty"`
}

// HostTrafficResult is a Local Host's traffic over time.
type HostTrafficResult struct {
	From   time.Time   `json:"from"`
	To     time.Time   `json:"to"`
	StepS  float64     `json:"stepSeconds"`
	Source Source      `json:"source"`
	Points []HostPoint `json:"points"`
	// EstimatedBytes is how many of the bytes shown were scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes"`
}

// HostSummary is a Local Host's traffic over a range, broken down by Peer and port.
// Received and Sent are the Local Host's own: from and to Remote IPs and other Local
// Hosts.
type HostSummary struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Source Source    `json:"source"`
	// Addresses are the Local Host's addresses with traffic (one, unless it is a prefix).
	Addresses           []HostAddress `json:"addresses"`
	LocalIsExporterHost bool          `json:"localIsExporterHost,omitempty"`
	ReceivedBytes       float64       `json:"receivedBytes"`
	SentBytes           float64       `json:"sentBytes"`
	// RemoteBytes is the part with Remote IPs, InternalBytes the part with Local Hosts.
	RemoteBytes   float64 `json:"remoteBytes"`
	InternalBytes float64 `json:"internalBytes"`
	// Flows counts the Flows the Local Host took part in, except Internal ones it
	// received: Rollups count those for the Local Host that sent them.
	Flows float64 `json:"flows"`
	// EstimatedBytes is the part of Received and Sent scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes"`
	// Ports are Service Ports; LocalPeers other Local Hosts (grouped by HostGroups);
	// Countries and ASNs the Remote IPs' countries and ASN Owners.
	Ports      []HostItem `json:"ports"`
	LocalPeers []HostItem `json:"localPeers"`
	Countries  []HostItem `json:"countries"`
	ASNs       []HostItem `json:"asns"`
}

// HostAddress is one address of a Local Host.
type HostAddress struct {
	Address       string  `json:"address"`
	ReceivedBytes float64 `json:"receivedBytes"`
	SentBytes     float64 `json:"sentBytes"`
	TotalBytes    float64 `json:"totalBytes"`
}

// HostItem is one ranked value in a HostSummary.
type HostItem struct {
	Protocol    uint8  `json:"protocol,omitempty"`
	ServicePort uint16 `json:"servicePort,omitempty"`
	// Host is a Local Peer: an address, or a host group's prefix with Addresses.
	Host          string  `json:"host,omitempty"`
	Addresses     int     `json:"addresses,omitempty"`
	Country       string  `json:"country,omitempty"`
	ASN           uint32  `json:"asn,omitempty"`
	ASNOrg        string  `json:"asnOrg,omitempty"`
	ReceivedBytes float64 `json:"receivedBytes"`
	SentBytes     float64 `json:"sentBytes"`
	TotalBytes    float64 `json:"totalBytes"`
	Flows         float64 `json:"flows"`
	// EstimatedBytes is the part of TotalBytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes,omitempty"`
}
