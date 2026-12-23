package flowdata

import (
	"context"
	"net/netip"
	"time"
)

// DomainRollupDelay is how long after a Flow is received it is counted in Domain
// Rollups.
const DomainRollupDelay = 5 * time.Minute

// DomainQuery asks for the busiest Registrable Domains.
type DomainQuery struct {
	From, To time.Time
	Exporter netip.Addr
	// LocalHosts, when not nil, keeps the traffic of these Local Hosts (addresses).
	LocalHosts []string
	// Device, when set, keeps the traffic that counts as a Device's.
	Device *DeviceTraffic
	Limit  int
}

// Rollups validates q, applies the default and the largest Limit, and says which Domain
// Rollups answer it, chosen as for Top. The result starts empty. An engine passes itself as
// h.
func (q *DomainQuery) Rollups(ctx context.Context, h Holder) (Granularity, DomainResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > MaxRange {
		return "", DomainResult{}, ErrInvalidRange
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, MaxTopLimit)
	g, to, err := finestRollups(ctx, h, listGranularity(q.From, q.To), TableDomainMinute, TableDomainHour, q.From, q.To)
	return g, DomainResult{From: q.From.UTC().Truncate(g.Bucket()), To: to, Source: Source(g), Items: []DomainItem{}}, err
}

// DomainItem is one Registrable Domain's traffic; Registrable is "" for traffic whose
// Remote IP no Local Host looked up.
type DomainItem struct {
	Registrable   string  `json:"registrable"`
	ReceivedBytes float64 `json:"receivedBytes"`
	SentBytes     float64 `json:"sentBytes"`
	TotalBytes    float64 `json:"totalBytes"`
	Flows         uint64  `json:"flows"`
	// LocalHosts and Devices count who used it.
	LocalHosts int `json:"localHosts"`
	Devices    int `json:"devices"`
}

// DomainResult is a ranked list of Registrable Domains.
type DomainResult struct {
	From   time.Time    `json:"from"`
	To     time.Time    `json:"to"`
	Source Source       `json:"source"`
	Items  []DomainItem `json:"items"`
	// TotalBytes is every byte counted in the range, with or without a domain.
	TotalBytes float64 `json:"totalBytes"`
	// Count is how many Registrable Domains had traffic, "" not counted.
	Count int `json:"count"`
	// CountedThrough is how far Domain Rollups are built: later traffic isn't counted yet.
	// Since is the first bucket counted. Both are nil before anything was counted.
	CountedThrough *time.Time `json:"countedThrough,omitempty"`
	Since          *time.Time `json:"since,omitempty"`
}
