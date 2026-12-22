package flowdata

import (
	"errors"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// MaxFlowList is the most Flows one page returns; MaxFlowOffset the deepest page.
const (
	MaxFlowList   = 1000
	MaxFlowOffset = 100_000
)

// FlowSort is what a Flow list is ordered by.
type FlowSort string

// Flow list orders.
const (
	SortEnd      FlowSort = "end"
	SortStart    FlowSort = "start"
	SortBytes    FlowSort = "bytes"
	SortPackets  FlowSort = "packets"
	SortDuration FlowSort = "duration"
)

// ErrUnknownSort is returned for an unsupported FlowSort.
var ErrUnknownSort = errors.New("flowdata: unknown sort")

// FlowQuery filters, sorts and pages raw Flows that overlap [From, To). Zero filters
// match everything.
type FlowQuery struct {
	From, To time.Time
	Exporter netip.Addr
	// LocalHosts, when not nil, keeps Flows with one of these Local Hosts (addresses) at
	// either end; none matches nothing.
	LocalHosts []string
	// Remote keeps Flows with this Remote IP.
	Remote netip.Addr
	// RemoteNet keeps Flows whose Remote IP is in this IPv4 network; the zero value keeps all.
	RemoteNet netip.Prefix
	// ASN and Country keep Flows whose Remote IP had them; HasASN says ASN is set (ASN
	// 0 is "unknown").
	ASN     uint32
	HasASN  bool
	Country string
	// Protocol keeps one IP protocol when HasProtocol is set.
	Protocol    uint8
	HasProtocol bool
	// Port keeps Flows with this port at either end, before or after NAT.
	Port uint16
	// Domain keeps Flows whose domain is this name or under it ("bbc.co.uk" keeps
	// "www.bbc.co.uk"); NoDomain keeps Inbound and Outbound Flows without one.
	Domain   string
	NoDomain bool
	// Device keeps Flows whose Local Host, or Internal Peer, was this MAC.
	Device string
	// DeviceMACs are the MACs merged into Device, which count as it. The
	// caller reads them from the Flow Store's state.
	DeviceMACs []string
	// Directions keeps these Directions; empty keeps all.
	Directions []flow.Direction
	Sort       FlowSort
	// Asc sorts ascending; the default is descending (newest, largest first).
	Asc    bool
	Limit  int
	Offset int
}

// FlowItem is one raw Flow in a list.
type FlowItem struct {
	// ID finds the Flow again for its detail view.
	ID                  string    `json:"id"`
	Exporter            string    `json:"exporter"`
	Start               time.Time `json:"start"`
	End                 time.Time `json:"end"`
	Direction           string    `json:"direction"`
	Src                 string    `json:"src"`
	Dst                 string    `json:"dst"`
	SrcPort             uint16    `json:"srcPort"`
	DstPort             uint16    `json:"dstPort"`
	LocalHost           string    `json:"localHost,omitempty"`
	LocalIsExporterHost bool      `json:"localIsExporterHost,omitempty"`
	LocalPort           uint16    `json:"localPort"`
	Peer                string    `json:"peer,omitempty"`
	PeerPort            uint16    `json:"peerPort"`
	Protocol            uint8     `json:"protocol"`
	// ServicePort is whichever of the two ports identifies the service.
	ServicePort uint16 `json:"servicePort"`
	Bytes       uint64 `json:"bytes"`
	Packets     uint64 `json:"packets"`
	// SamplingRate is N when the Exporter sampled 1 in N packets: Bytes and Packets are
	// then estimates, scaled up by N.
	SamplingRate uint32 `json:"samplingRate,omitempty"`
	Country      string `json:"country,omitempty"`
	ASN          uint32 `json:"asn,omitempty"`
	ASNOrg       string `json:"asnOrg,omitempty"`
	// Domain is the name the Local Host looked up for the Remote IP, if known.
	Domain string `json:"domain,omitempty"`
}

// FlowPage is one page of raw Flows.
type FlowPage struct {
	Items []FlowItem `json:"items"`
	// Total is how many Flows match.
	Total int `json:"total"`
	// RawFrom is the start of the oldest raw Flows still kept; nil when there are none.
	RawFrom *time.Time `json:"rawFrom,omitempty"`
	// CappedFrom is set when the groups were counted from here and not from the start of
	// the range, because by=peer covers at most MaxPeerGroupRange and raw Flows older
	// than this are kept.
	CappedFrom *time.Time `json:"cappedFrom,omitempty"`
}

// FlowGroupBy is what FlowGroups sums the Flows by.
type FlowGroupBy string

// Flow groupings. An Internal Flow has a Local Host at each end, so grouped by Local Host
// or by Peer it counts under both ends, as the Local Host filter keeps it for both.
const (
	GroupLocalHost FlowGroupBy = "host"
	GroupPeer      FlowGroupBy = "peer"
	GroupService   FlowGroupBy = "service"
	GroupExporter  FlowGroupBy = "exporter"
)

// MaxFlowGroups is the most groups FlowGroups returns.
const MaxFlowGroups = 500

// MaxPeerGroupRange is the most of a range that Flows summed by Peer cover: the groups are
// counted from MaxPeerGroupRange before its end. Their cost grows with the number of
// distinct Peers, which grows with the range: over 3.5M Flows with a Peer each, 7 days
// took about 95 ms and 30 days 455 ms. It matches the default raw retention, but retention
// keeps whole days, so any longer range is cut by up to a day even at the default.
const MaxPeerGroupRange = 7 * 24 * time.Hour

// ErrUnknownGroup is returned for an unsupported FlowGroupBy.
var ErrUnknownGroup = errors.New("flowdata: unknown grouping")

// FlowGroup sums the Flows of one group.
type FlowGroup struct {
	// Key is the group's Local Host, Peer or Exporter address. It is empty for Flows
	// without one (a Transit Flow has no Local Host or Peer), and by Service.
	Key string `json:"key"`
	// Internal says the Peer is a Local Host: the other end of Internal Flows.
	Internal bool `json:"internal,omitempty"`
	// Protocol and ServicePort are the Service, by Service.
	Protocol    uint8  `json:"protocol"`
	ServicePort uint16 `json:"servicePort"`
	Flows       uint64 `json:"flows"`
	Bytes       uint64 `json:"bytes"`
	Packets     uint64 `json:"packets"`
}

// FlowGroupPage is the groups with the most bytes among the Flows a FlowQuery matches.
type FlowGroupPage struct {
	Groups []FlowGroup `json:"groups"`
	// Total is how many groups there are: more than len(Groups) when they were capped.
	Total int `json:"total"`
	// RawFrom is the start of the oldest raw Flows still kept; nil when there are none.
	RawFrom *time.Time `json:"rawFrom,omitempty"`
	// CappedFrom is set when the groups were counted from here and not from the start of
	// the range, because by=peer covers at most MaxPeerGroupRange and raw Flows older
	// than this are kept.
	CappedFrom *time.Time `json:"cappedFrom,omitempty"`
}

// ErrNotFound is returned for a Flow that doesn't exist (any more).
var ErrNotFound = errors.New("flowdata: not found")

// FlowDetail is one raw Flow with everything stored about it.
type FlowDetail struct {
	FlowItem
	ObservationDomain uint32           `json:"observationDomain"`
	Received          time.Time        `json:"received"`
	ExportTime        time.Time        `json:"exportTime"`
	TimeEstimated     bool             `json:"timeEstimated"`
	PostNATSrc        string           `json:"postNatSrc,omitempty"`
	PostNATDst        string           `json:"postNatDst,omitempty"`
	PostNATSrcPort    uint16           `json:"postNatSrcPort,omitempty"`
	PostNATDstPort    uint16           `json:"postNatDstPort,omitempty"`
	IngressInterface  uint32           `json:"ingressInterface"`
	EgressInterface   uint32           `json:"egressInterface"`
	Fields            []flow.FieldView `json:"fields"`
	// FieldsError says why the stored fields couldn't be decoded.
	FieldsError string `json:"fieldsError,omitempty"`
	// Biflow is "forward" or "reverse" for one direction of an RFC 5103 biflow record,
	// which Flowmon stores as two Flows; empty otherwise.
	Biflow string `json:"biflow,omitempty"`
}
