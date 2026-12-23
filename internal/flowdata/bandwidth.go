package flowdata

import (
	"context"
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

// NewBandwidth validates q and lays out the answer: the store it comes from, the step, and
// one empty point per bucket. The step is the one that fits MaxPoints, or the width of the
// store's buckets when the finer stores no longer hold the range. An engine passes itself
// as h, and adds what it reads with Add.
func NewBandwidth(ctx context.Context, h Holder, q BandwidthQuery) (BandwidthResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > MaxRange {
		return BandwidthResult{}, ErrInvalidRange
	}
	if q.MaxPoints <= 0 {
		q.MaxPoints = 300
	}
	step := StepFor(q.To.Sub(q.From), q.MaxPoints)
	tables := []Table{TableFlows, TableRollupMinute, TableRollupHour}
	switch {
	case step >= time.Hour:
		tables = tables[2:]
	case step >= time.Minute || q.To.Sub(q.From) > MaxRawRange:
		tables = tables[1:]
	}
	t, err := finest(ctx, h, q.From, q.To, tables...)
	if err != nil {
		return BandwidthResult{}, err
	}
	source, to := SourceRaw, q.To.UTC()
	if t != TableFlows {
		g := Minute
		if t == TableRollupHour {
			g = Hour
		}
		source, step = Source(g), max(step, g.Bucket())
		if t != tables[0] {
			to = bucketEnd(to, g)
		}
	}
	from := q.From.UTC().Truncate(step)
	res := BandwidthResult{From: from, To: to, Step: step, StepS: step.Seconds(), Source: source}
	for t := from; t.Before(to); t = t.Add(step) {
		res.Points = append(res.Points, BandwidthPoint{Time: t})
	}
	return res, nil
}

// Add counts bytes into the bucket that starts at bucket, as bits per second over the
// step, and adds estimated (the part scaled up from sampled Flows) to the estimates.
// Bytes of a bucket outside the range are dropped.
func (r *BandwidthResult) Add(bucket time.Time, inbound, outbound, internal, estimated float64) {
	d := bucket.Sub(r.From)
	if d < 0 || d%r.Step != 0 || int(d/r.Step) >= len(r.Points) {
		return
	}
	secs := r.Step.Seconds()
	p := &r.Points[d/r.Step]
	p.InboundBps += inbound * 8 / secs
	p.OutboundBps += outbound * 8 / secs
	p.InternalBps += internal * 8 / secs
	if estimated > 0 {
		p.EstimatedBps += estimated * 8 / secs
		r.EstimatedBytes += estimated
	}
}
