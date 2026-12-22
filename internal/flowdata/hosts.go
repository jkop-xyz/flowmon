package flowdata

import (
	"context"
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

// Validate fails for a range a query about a Local Host doesn't accept.
func (q HostQuery) Validate() error {
	if !q.To.After(q.From) || q.To.Sub(q.From) > MaxRange {
		return ErrInvalidRange
	}
	return nil
}

// Rollups validates q and says where its lists, totals and addresses are read: from the
// Rollups of a granularity with a bucket in [from, to), chosen as for Top. An engine passes
// itself as h.
func (q HostQuery) Rollups(ctx context.Context, h Holder) (g Granularity, from, to time.Time, err error) {
	if err := q.Validate(); err != nil {
		return "", from, to, err
	}
	g, to, err = finestRollups(ctx, h, listGranularity(q.From, q.To), TableRollupMinute, TableRollupHour, q.From, q.To)
	return g, q.From.UTC().Truncate(g.Bucket()), to, err
}

// NewHostTraffic validates q and lays out the answer of HostTraffic: the Rollups it is read
// from, the step, which is never finer than they are, and one empty point per bucket. An
// engine passes itself as h, and adds what it reads with Add.
func NewHostTraffic(ctx context.Context, h Holder, q HostQuery) (Granularity, HostTrafficResult, error) {
	if err := q.Validate(); err != nil {
		return "", HostTrafficResult{}, err
	}
	if q.MaxPoints <= 0 {
		q.MaxPoints = 300
	}
	step := StepFor(q.To.Sub(q.From), q.MaxPoints)
	want := Minute
	if step >= time.Hour {
		want = Hour
	}
	g, to, err := finestRollups(ctx, h, want, TableRollupMinute, TableRollupHour, q.From, q.To)
	if err != nil {
		return "", HostTrafficResult{}, err
	}
	step = max(step, g.Bucket())
	res := HostTrafficResult{From: q.From.UTC().Truncate(step), To: to, Step: step, StepS: step.Seconds(), Source: Source(g), Points: []HostPoint{}}
	for t := res.From; t.Before(to); t = t.Add(step) {
		res.Points = append(res.Points, HostPoint{Time: t})
	}
	return g, res, nil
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
	From   time.Time     `json:"from"`
	To     time.Time     `json:"to"`
	Step   time.Duration `json:"-"`
	StepS  float64       `json:"stepSeconds"`
	Source Source        `json:"source"`
	Points []HostPoint   `json:"points"`
	// EstimatedBytes is how many of the bytes shown were scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes"`
}

// Add counts bytes into the bucket that starts at bucket. Those of a bucket outside the
// range are dropped.
func (r *HostTrafficResult) Add(bucket time.Time, received, sent, estimated float64) {
	d := bucket.Sub(r.From)
	if d < 0 || d%r.Step != 0 || int(d/r.Step) >= len(r.Points) {
		return
	}
	p, perSecond := &r.Points[d/r.Step], 8/r.Step.Seconds()
	p.ReceivedBps += received * perSecond
	p.SentBps += sent * perSecond
	p.EstimatedBps += estimated * perSecond
	r.EstimatedBytes += estimated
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
