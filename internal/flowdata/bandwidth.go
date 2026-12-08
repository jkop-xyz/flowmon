package flowdata

import (
	"net/netip"
	"time"
)

// MaxRawRange is the longest range raw-Flow queries accept. Longer ranges use Rollups.
const MaxRawRange = 8 * 24 * time.Hour

// MaxRange is the longest range any query accepts: the default hour Rollup retention.
const MaxRange = 731 * 24 * time.Hour

// Source names the store a query was answered from.
type Source string

// Sources, from finest to coarsest.
const (
	SourceRaw    Source = "raw"
	SourceMinute Source = "minute"
	SourceHour   Source = "hour"
)

// BandwidthQuery asks for traffic over time.
type BandwidthQuery struct {
	From, To time.Time
	// Exporter restricts the query to one Exporter; invalid means all Exporters.
	Exporter netip.Addr
	// MaxPoints bounds the number of buckets; the step is chosen to fit. 0 means 300.
	MaxPoints int
}

// BandwidthPoint is one time bucket. Rates are bits per second over the bucket.
type BandwidthPoint struct {
	Time        time.Time `json:"t"`
	InboundBps  float64   `json:"inboundBps"`
	OutboundBps float64   `json:"outboundBps"`
	InternalBps float64   `json:"internalBps"`
	// EstimatedBps is the part of the three that was scaled up from sampled Flows.
	EstimatedBps float64 `json:"estimatedBps,omitempty"`
}

// BandwidthResult is the series for a BandwidthQuery.
type BandwidthResult struct {
	From   time.Time        `json:"from"`
	To     time.Time        `json:"to"`
	Step   time.Duration    `json:"-"`
	StepS  float64          `json:"stepSeconds"`
	Source Source           `json:"source"`
	Points []BandwidthPoint `json:"points"`
	// EstimatedBytes is how many of the bytes shown were scaled up from sampled Flows.
	EstimatedBytes float64 `json:"estimatedBytes"`
}

// niceSteps are the bucket sizes the Overview can use.
var niceSteps = []time.Duration{
	10 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute,
	10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour,
	6 * time.Hour, 12 * time.Hour, 24 * time.Hour,
}

// StepFor picks the smallest nice step that keeps a range within maxPoints buckets.
func StepFor(rng time.Duration, maxPoints int) time.Duration {
	for _, s := range niceSteps {
		if rng/s <= time.Duration(maxPoints) {
			return s
		}
	}
	return niceSteps[len(niceSteps)-1]
}
