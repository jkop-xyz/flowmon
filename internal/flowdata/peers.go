package flowdata

import (
	"context"
	"net/netip"
	"time"
)

// MaxPeerRows is the most rows HostPeers returns.
const MaxPeerRows = 500

// PeerKind says whether a Peer is a Remote IP or another Local Host.
type PeerKind string

// Peer kinds.
const (
	PeerKindRemote PeerKind = "remote"
	PeerKindLocal  PeerKind = "local"
)

// PeersQuery asks who a Local Host or Device talked to, over what service, in [From, To).
type PeersQuery struct {
	From, To time.Time
	Exporter netip.Addr
	// LocalHosts are the subject's addresses (as HostAddresses lists them); none matches
	// nothing. Ignored when Device is set.
	LocalHosts []string
	// Device, when set, makes a Device the subject, with the MACs merged into it.
	Device     string
	DeviceMACs []string
	// Limit bounds the rows; 0 or more than MaxPeerRows means MaxPeerRows.
	Limit int
}

// PeerRow is the traffic between the subject and one Peer over one service.
type PeerRow struct {
	// Peer is the other end: a Remote IP, or an address of another Local Host.
	Peer string   `json:"peer"`
	Kind PeerKind `json:"kind"`
	// Protocol and ServicePort name the service (0 and 0 when the Flows had no ports).
	Protocol    uint8  `json:"protocol"`
	ServicePort uint16 `json:"servicePort"`
	// Addresses is how many addresses a Host Label's prefix stands for, when the Peer is one
	// (only in the answer from Rollups, which groups Local Peers by label).
	Addresses int `json:"addresses,omitempty"`
	// Country is the Remote IP's; empty for a Local Host.
	Country       string  `json:"country,omitempty"`
	ReceivedBytes float64 `json:"receivedBytes"`
	SentBytes     float64 `json:"sentBytes"`
	TotalBytes    float64 `json:"totalBytes"`
	Flows         float64 `json:"flows"`
	// EstimatedBytes is the part of TotalBytes scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes,omitempty"`
}

// PeersResult lists the subject's Peers by service, busiest first.
type PeersResult struct {
	// From and To are the time counted. An answer from lists counts their whole hours or days.
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Source is hour or day, for the lists that answered; empty when raw Flows did.
	Source Source `json:"source,omitempty"`
	// Exact is set when raw Flows answered. It is false, with no Items, when they can't, and
	// Reason says why. The caller then answers from Top Remote IPs and Rollups, which have
	// no service per Peer.
	Exact  bool         `json:"exact"`
	Reason ApproxReason `json:"reason,omitempty"`
	// Truncated is set when more rows matched than Limit.
	Truncated bool      `json:"truncated,omitempty"`
	Items     []PeerRow `json:"items"`
}

// ApproxReason says why raw Flows can't answer a PeersQuery exactly.
type ApproxReason string

// Reasons.
const (
	// ReasonRange: the range is longer than RawRemoteRange.
	ReasonRange ApproxReason = "range"
	// ReasonRetention: the range starts before the oldest raw Flows kept, and Rollups hold
	// older traffic, so some was dropped.
	ReasonRetention ApproxReason = "retention"
)

// PeersReason says why raw Flows can't answer [from, to) exactly, or "" when they can.
// firstRaw is the oldest raw day, zero when there is none. Before it, the answer is still
// exact when the Rollups hold nothing older either: on the first day after install there is
// nothing to miss. oldestRollup is read only then.
func PeersReason(ctx context.Context, from, to, firstRaw time.Time, oldestRollup func(context.Context) (time.Time, error)) (ApproxReason, error) {
	if to.Sub(from) > RawRemoteRange {
		return ReasonRange, nil
	}
	if !firstRaw.IsZero() && !from.Before(firstRaw) {
		return "", nil
	}
	oldest, err := oldestRollup(ctx)
	if err != nil || oldest.IsZero() || (!firstRaw.IsZero() && !oldest.Before(firstRaw)) {
		return "", err
	}
	return ReasonRetention, nil
}
