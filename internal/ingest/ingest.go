// Package ingest turns decoded records into stored Flows: normalise, classify, then
// write to the Flow Store in batches. It also keeps the per-Exporter timing shown in
// the Sources page truth panel.
package ingest

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/ipfix"
)

// Writer stores Flows. A flowdata.Store implements it.
type Writer interface {
	Write(ctx context.Context, flows []flow.Flow) error
}

// Options configure a Pipeline.
type Options struct {
	Writer Writer
	// Observe, if set, sees each batch after it is written, for state that follows Flows,
	// such as the addresses Devices use (flowstore.Store.SaveDeviceAddresses).
	Observe    func(ctx context.Context, flows []flow.Flow) error
	Classifier *classify.Classifier
	// Enrich, if set, adds GeoIP data to each classified Flow just before it is stored.
	Enrich func(*flow.Flow)
	Logger *slog.Logger
	// BatchSize and FlushInterval bound how long Flows wait before being written.
	BatchSize     int
	FlushInterval time.Duration
	// QueueSize bounds Flows waiting to be written; beyond it new Flows are dropped and counted.
	QueueSize int
	// ShutdownGrace is how long Run may go on writing after its context ends, all batches
	// together. What isn't written by then is discarded and counted.
	ShutdownGrace time.Duration
	// WatermarkOverride, if set, replaces the Watermark learned from Flow durations.
	WatermarkOverride time.Duration
	// OnInterfaceName receives interface names an Exporter reports in Options records
	// (interfaceName scoped by an interface number).
	OnInterfaceName func(exporter netip.Addr, index uint32, name string, at time.Time)
	// SamplingRate is the rate set by hand for an Exporter that samples without
	// announcing it (0: none). A rate the Exporter announces wins.
	SamplingRate func(exporter netip.Addr) uint32
	// MultiplePoints reports whether an Exporter sees the same traffic at several
	// points, so its duplicate Flows are removed.
	MultiplePoints func(exporter netip.Addr) bool
	Now            func() time.Time
}

// Watermark parameters (ADR 0004): the 99th percentile of Flow durations over the last
// 24 hours, capped, plus a margin. Flows arriving more than LateLimit past it are dropped.
const (
	WatermarkWindow = 24 * time.Hour
	WatermarkCap    = 35 * time.Minute
	WatermarkMargin = 2 * time.Minute
	LateLimit       = 2 * time.Hour
	durationSamples = 4096
)

// Pipeline implements collector.RecordSink.
type Pipeline struct {
	opts  Options
	norm  *flow.Normalizer
	queue chan flow.Flow

	mu       sync.Mutex
	timing   map[netip.Addr]*timing
	ifs      map[netip.Addr]map[uint32]*InterfaceStats
	sampling map[netip.Addr]*collector.SamplingStatus
	counting map[netip.Addr]*collector.CountingStatus
	dedups   map[netip.Addr]*dedup

	written      atomic.Uint64
	discarded    atomic.Uint64
	oldest       atomic.Int64 // Unix nanoseconds when the oldest Flow not written yet was received, or 0
	dropped      atomic.Uint64
	lastWrite    atomic.Int64 // Unix nanoseconds of the last successful write
	batched      atomic.Int64 // Flows in the batch being filled
	late         atomic.Uint64
	future       atomic.Uint64
	writeErrors  atomic.Uint64
	noAddresses  atomic.Uint64
	optionsCount atomic.Uint64
	natEvents    atomic.Uint64
}

// New returns a Pipeline. Call Run to start writing.
func New(opts Options) *Pipeline {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 5000
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = time.Second
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = 100_000
	}
	if opts.ShutdownGrace <= 0 {
		opts.ShutdownGrace = 30 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Classifier == nil {
		opts.Classifier = classify.New(classify.DefaultLocalNetworks())
	}
	return &Pipeline{
		opts:     opts,
		norm:     flow.NewNormalizer(),
		queue:    make(chan flow.Flow, opts.QueueSize),
		timing:   map[netip.Addr]*timing{},
		ifs:      map[netip.Addr]map[uint32]*InterfaceStats{},
		sampling: map[netip.Addr]*collector.SamplingStatus{},
		counting: map[netip.Addr]*collector.CountingStatus{},
		dedups:   map[netip.Addr]*dedup{},
	}
}

// Records implements collector.RecordSink. It never blocks the collector: when the
// write queue is full, Flows are dropped and counted.
func (p *Pipeline) Records(exporter netip.Addr, records []ipfix.Record) {
	now := p.opts.Now()
	for _, rec := range records {
		f, err := p.norm.Normalize(exporter, rec, now)
		switch {
		case errors.Is(err, flow.ErrOptionsRecord):
			p.optionsCount.Add(1)
			p.interfaceNames(exporter, rec, now)
			continue
		case errors.Is(err, flow.ErrNATEvent):
			// A NAT session event counts no traffic, but says what the router's WAN
			// address is, as NAT'd Flows do.
			p.natEvents.Add(1)
			p.opts.Classifier.Learn(&f, now)
			continue
		case errors.Is(err, flow.ErrNoAddresses):
			p.noAddresses.Add(1)
			continue
		case err != nil:
			continue
		}
		p.accept(exporter, f, now)
		// A biflow record (RFC 5103) is both directions: the reverse becomes its own Flow.
		if r, ok := flow.Reverse(f, rec); ok {
			p.accept(exporter, r, now)
		}
	}
}

// accept removes duplicates, then scales, classifies and queues one Flow.
func (p *Pipeline) accept(exporter netip.Addr, f flow.Flow, now time.Time) {
	if p.duplicate(exporter, &f) {
		return
	}
	p.applySampling(exporter, &f)
	p.opts.Classifier.Classify(&f, now)
	p.countDirection(exporter, &f)
	p.countInterfaces(exporter, &f)
	switch p.observe(exporter, &f, now) {
	case arrivedLate:
		p.late.Add(1)
		return
	case arrivedAhead:
		p.future.Add(1)
		return
	}
	select {
	case p.queue <- f:
	default:
		p.dropped.Add(1)
	}
}

// Run writes queued Flows until ctx is done, then writes what is left. A batch the Flow
// Store can't take yet is kept: Write waits, the queue fills behind it, and what doesn't
// fit in the queue is dropped and counted.
func (p *Pipeline) Run(ctx context.Context) {
	ticker := time.NewTicker(p.opts.FlushInterval)
	defer ticker.Stop()
	batch := make([]flow.Flow, 0, p.opts.BatchSize)
	// A shutdown must not lose the last Flows, so writes get their own context.
	wctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer context.AfterFunc(ctx, func() {
		select {
		case <-wctx.Done():
		case <-time.After(p.opts.ShutdownGrace):
			cancel()
		}
	})()

	add := func(f flow.Flow) {
		batch = append(batch, f)
		p.batched.Store(int64(len(batch)))
		if len(batch) == 1 {
			p.oldest.Store(f.Received.UnixNano())
		}
	}
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if p.opts.Enrich != nil {
			for i := range batch {
				p.opts.Enrich(&batch[i])
			}
		}
		err := p.opts.Writer.Write(wctx, batch)
		if err == nil && p.opts.Observe != nil {
			octx, cancel := context.WithTimeout(wctx, 30*time.Second)
			if oerr := p.opts.Observe(octx, batch); oerr != nil {
				p.opts.Logger.Error("recording state from flows", "flows", len(batch), "err", oerr)
			}
			cancel()
		}
		if err != nil {
			p.writeErrors.Add(1)
			p.discarded.Add(uint64(len(batch)))
			p.opts.Logger.Error("writing flows; they are discarded", "flows", len(batch), "err", err)
		} else {
			p.written.Add(uint64(len(batch)))
			p.lastWrite.Store(time.Now().UnixNano())
		}
		// What is in the queue was received about when the last of the batch was, or later.
		if len(p.queue) > 0 {
			p.oldest.Store(batch[len(batch)-1].Received.UnixNano())
		} else {
			p.oldest.Store(0)
		}
		batch = batch[:0]
		p.batched.Store(0)
	}

	for {
		select {
		case f := <-p.queue:
			add(f)
			if len(batch) >= p.opts.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case f := <-p.queue:
					add(f)
					if len(batch) >= p.opts.BatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

// OldestWaiting is when the oldest Flow that is not written yet was received, or zero when
// none waits.
func (p *Pipeline) OldestWaiting() time.Time {
	if ns := p.oldest.Load(); ns != 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// LateFor is how long after its end a Flow can still be written: accepted from now on, or
// accepted before and waiting for the Flow Store. A day that ended longer ago gets no more
// Flows. A Watermark can grow until a Flow arrives, so the largest one counts, not today's.
func (p *Pipeline) LateFor() time.Duration {
	watermark := WatermarkCap + WatermarkMargin
	if p.opts.WatermarkOverride > 0 {
		watermark = p.opts.WatermarkOverride
	}
	var waited time.Duration
	if oldest := p.OldestWaiting(); !oldest.IsZero() {
		waited = max(p.opts.Now().Sub(oldest), 0)
	}
	return watermark + LateLimit + waited
}

// Stats are pipeline counters.
type Stats struct {
	Written uint64 `json:"written"`
	// Dropped Flows didn't fit in the write queue.
	Dropped uint64 `json:"dropped"`
	Late    uint64 `json:"late"`
	// Future Flows were dated more than flow.FutureLimit ahead of their arrival.
	Future uint64 `json:"future"`
	// WriteErrors are batches the Flow Store refused or failed on for flowdata.BusyFor, or
	// that a shutdown left no time for.
	// Their Flows are Discarded.
	WriteErrors uint64 `json:"writeErrors"`
	Discarded   uint64 `json:"discarded"`
	NoAddresses uint64 `json:"noAddresses"`
	Options     uint64 `json:"optionsRecords"`
	// NATEvents are NAT session events (RouterOS sends them): no traffic, not Flows.
	NATEvents uint64 `json:"natEvents"`
	// Queued Flows wait to be written: in the queue (of QueueCapacity) or the next batch.
	Queued        int `json:"queued"`
	QueueCapacity int `json:"queueCapacity"`
	// LastWrite is when Flows were last written to the Flow Store.
	LastWrite *time.Time `json:"lastWrite,omitempty"`
}

// Stats returns the pipeline counters.
func (p *Pipeline) Stats() Stats {
	st := Stats{
		Written:       p.written.Load(),
		Dropped:       p.dropped.Load(),
		Late:          p.late.Load(),
		Future:        p.future.Load(),
		WriteErrors:   p.writeErrors.Load(),
		Discarded:     p.discarded.Load(),
		NoAddresses:   p.noAddresses.Load(),
		Options:       p.optionsCount.Load(),
		NATEvents:     p.natEvents.Load(),
		Queued:        len(p.queue) + int(p.batched.Load()),
		QueueCapacity: cap(p.queue),
	}
	if ns := p.lastWrite.Load(); ns != 0 {
		t := time.Unix(0, ns).UTC()
		st.LastWrite = &t
	}
	return st
}

// timingSamples is how many recent Flows the timing medians are taken over.
const timingSamples = 512

type timing struct {
	exportDelay []time.Duration // received - export time: the exporter's clock against ours
	endLag      []time.Duration // export time - flow end: how long after ending a Flow is exported
	next        int
	flows       uint64
	estimated   uint64
	late        uint64
	future      uint64

	durations durations
}

// durations are the last durationSamples Flow durations of the last WatermarkWindow. They
// are kept in order as they come and go, because the Watermark is read for every Flow.
type durations struct {
	recent []sample        // oldest first
	sorted []time.Duration // the durations of recent, shortest first
}

type sample struct {
	at  time.Time
	dur time.Duration
}

func (d *durations) add(s sample) {
	if len(d.recent) == durationSamples {
		d.dropOldest()
	}
	d.recent = append(d.recent, s)
	i, _ := slices.BinarySearch(d.sorted, s.dur)
	d.sorted = slices.Insert(d.sorted, i, s.dur)
}

func (d *durations) dropOldest() {
	i, _ := slices.BinarySearch(d.sorted, d.recent[0].dur)
	d.sorted = slices.Delete(d.sorted, i, i+1)
	d.recent = d.recent[1:]
}

// p99 is the 99th percentile of the durations as of now, or 0 without any.
func (d *durations) p99(now time.Time) time.Duration {
	for len(d.recent) > 0 && now.Sub(d.recent[0].at) > WatermarkWindow {
		d.dropOldest()
	}
	if len(d.sorted) == 0 {
		return 0
	}
	return d.sorted[len(d.sorted)*99/100]
}

// arrival says whether a Flow arrived in time to be kept.
type arrival uint8

const (
	arrivedOnTime arrival = iota
	arrivedLate
	// arrivedAhead Flows are dated more than flow.FutureLimit ahead of their arrival.
	arrivedAhead
)

// observe records timing for f and says whether it arrived in time to be kept.
func (p *Pipeline) observe(exporter netip.Addr, f *flow.Flow, now time.Time) arrival {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.timing[exporter]
	if t == nil {
		t = &timing{}
		p.timing[exporter] = t
	}
	if limit := now.Add(flow.FutureLimit); f.End.After(limit) || f.ExportTime.After(limit) {
		t.future++
		return arrivedAhead
	}
	if f.End.Before(now.Add(-p.watermarkLocked(t, now) - LateLimit)) {
		t.late++
		return arrivedLate
	}
	t.durations.add(sample{at: now, dur: f.End.Sub(f.Start)})
	t.flows++
	if f.TimeEstimated {
		t.estimated++
	}
	delay, lag := f.Received.Sub(f.ExportTime), f.ExportTime.Sub(f.End)
	if len(t.exportDelay) < timingSamples {
		t.exportDelay = append(t.exportDelay, delay)
		t.endLag = append(t.endLag, lag)
	} else {
		t.exportDelay[t.next] = delay
		t.endLag[t.next] = lag
		t.next = (t.next + 1) % timingSamples
	}
	return arrivedOnTime
}

func (p *Pipeline) watermarkLocked(t *timing, now time.Time) time.Duration {
	if p.opts.WatermarkOverride > 0 {
		return p.opts.WatermarkOverride
	}
	return min(max(t.durations.p99(now), 0), WatermarkCap) + WatermarkMargin
}

// Watermark returns an Exporter's Watermark: how long after a bucket ends its data may
// still change.
func (p *Pipeline) Watermark(exporter netip.Addr) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.timing[exporter]
	if t == nil {
		t = &timing{}
	}
	return p.watermarkLocked(t, p.opts.Now())
}

// MaxWatermark is the largest Watermark of any Exporter: data newer than now minus this
// may still change, so the UI shades it as incomplete.
func (p *Pipeline) MaxWatermark() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.opts.Now()
	w := p.watermarkLocked(&timing{}, now)
	for _, t := range p.timing {
		w = max(w, p.watermarkLocked(t, now))
	}
	return w
}

func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

// Clock skew beyond these limits gets a finding. Export time has whole-second
// resolution, so small values are noise.
const (
	clockAheadLimit  = 5 * time.Second
	clockBehindLimit = 60 * time.Second
)

// applySampling scales a sampled Flow's counts up to estimates and notes it.
func (p *Pipeline) applySampling(exporter netip.Addr, f *flow.Flow) {
	var manual uint32
	if p.opts.SamplingRate != nil {
		manual = p.opts.SamplingRate(exporter)
	}
	announced := f.SamplingRate
	applied := f.ApplySampling(manual)
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.sampling[exporter]
	if st == nil {
		st = &collector.SamplingStatus{}
		p.sampling[exporter] = st
	}
	st.AnnouncedRate, st.LastRate = announced, applied
	st.Flows++
	if applied > 0 {
		st.SampledFlows++
	}
}

// duplicate reports whether f repeats a Flow its Exporter already reported from
// another observation point, for Exporters marked as observing multiple points.
func (p *Pipeline) duplicate(exporter netip.Addr, f *flow.Flow) bool {
	if p.opts.MultiplePoints == nil || !p.opts.MultiplePoints(exporter) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.dedups[exporter]
	if d == nil {
		d = &dedup{}
		p.dedups[exporter] = d
	}
	if !d.duplicate(f) {
		return false
	}
	p.countingLocked(exporter).DuplicatesRemoved++
	return true
}

func (p *Pipeline) countingLocked(exporter netip.Addr) *collector.CountingStatus {
	st := p.counting[exporter]
	if st == nil {
		st = &collector.CountingStatus{}
		p.counting[exporter] = st
	}
	return st
}

// countDirection counts an Exporter's classified Flows, and those left uncounted.
func (p *Pipeline) countDirection(exporter netip.Addr, f *flow.Flow) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.countingLocked(exporter)
	st.Flows++
	if f.Direction == flow.DirectionUncounted {
		st.Uncounted++
	}
}

// Counting says how many of an Exporter's Flows were counted; nil before any arrived.
func (p *Pipeline) Counting(exporter netip.Addr) *collector.CountingStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.counting[exporter]
	if st == nil {
		return nil
	}
	c := *st
	return &c
}

// Sampling says whether an Exporter's Flows are sampled; nil before any arrived.
func (p *Pipeline) Sampling(exporter netip.Addr) *collector.SamplingStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.sampling[exporter]
	if st == nil {
		return nil
	}
	c := *st
	return &c
}

// Timing returns the timing panel for an Exporter, or nil before any Flow arrived.
func (p *Pipeline) Timing(exporter netip.Addr) *collector.TimingStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.timing[exporter]
	if t == nil || len(t.exportDelay) == 0 {
		return nil
	}
	delay, lag := median(t.exportDelay), median(t.endLag)
	st := &collector.TimingStatus{
		WatermarkSeconds:   p.watermarkLocked(t, p.opts.Now()).Seconds(),
		LateFlows:          t.late,
		FutureFlows:        t.future,
		Samples:            len(t.exportDelay),
		ClockOffsetSeconds: delay.Seconds(),
		ExportLagSeconds:   lag.Seconds(),
		Flows:              t.flows,
		EstimatedTimeFlows: t.estimated,
		Findings:           []collector.Finding{},
	}
	switch {
	case delay < -clockAheadLimit:
		st.Findings = append(st.Findings, collector.Finding{Severity: collector.SeverityWarning, Code: "clock_ahead",
			Message: "The Exporter's clock is ahead of Flowmon's by about " + (-delay).Round(time.Second).String() + ". Check NTP on the router."})
	case delay > clockBehindLimit:
		st.Findings = append(st.Findings, collector.Finding{Severity: collector.SeverityWarning, Code: "clock_behind",
			Message: "Export times are about " + delay.Round(time.Second).String() + " behind Flowmon's clock. Check NTP on the router."})
	}
	if t.late > 0 {
		st.Findings = append(st.Findings, collector.Finding{Severity: collector.SeverityWarning, Code: "late_flows",
			Message: "Some Flows arrived more than 2 hours after their Watermark and were dropped. Check the exporter's clock and timeouts."})
	}
	if t.future > 0 {
		st.Findings = append(st.Findings, collector.Finding{Severity: collector.SeverityWarning, Code: "future_flows",
			Message: "Some Flows were dated more than 14 hours ahead of Flowmon's clock and were dropped. Check the time on the router and on the host Flowmon runs on."})
	}
	if t.estimated > 0 {
		st.Findings = append(st.Findings, collector.Finding{Severity: collector.SeverityInfo, Code: "estimated_times",
			Message: "Some Flows carried no usable absolute times, so their times were derived from the export time."})
	}
	return st
}

// Interface element IDs that scope an interfaceName in Options records.
var interfaceScopes = []uint16{10, 14, 252, 253}

const ieInterfaceName = 82

// interfaceNames passes on interface names from an Options record.
func (p *Pipeline) interfaceNames(exporter netip.Addr, rec ipfix.Record, now time.Time) {
	if p.opts.OnInterfaceName == nil {
		return
	}
	nameField, ok := rec.Get(ieInterfaceName)
	if !ok {
		return
	}
	v, err := nameField.Value()
	if err != nil || v.Kind != ipfix.KindString || v.String == "" {
		return
	}
	for i := 0; i < int(rec.ScopeFieldCount) && i < len(rec.Fields); i++ {
		f := rec.Fields[i]
		for _, id := range interfaceScopes {
			if f.Spec.Enterprise == 0 && f.Spec.ID == id {
				if idx, err := f.Value(); err == nil && idx.Kind == ipfix.KindUnsigned && idx.Uint > 0 && idx.Uint <= 0xFFFFFFFF {
					p.opts.OnInterfaceName(exporter, uint32(idx.Uint), v.String, now)
					return
				}
			}
		}
	}
}

// InterfaceStats are live counts for one interface number of an Exporter, since start.
type InterfaceStats struct {
	Index uint32 `json:"index"`
	// FlowsIn and BytesIn count Flows that entered through the interface; Out, that left.
	FlowsIn  uint64 `json:"flowsIn"`
	FlowsOut uint64 `json:"flowsOut"`
	BytesIn  uint64 `json:"bytesIn"`
	BytesOut uint64 `json:"bytesOut"`
	// RemoteIn counts Flows entering here whose source is outside the Local Networks:
	// the WAN suggestion.
	RemoteIn uint64 `json:"remoteIn"`
}

const maxInterfacesPerExporter = 256

func (p *Pipeline) countInterfaces(exporter netip.Addr, f *flow.Flow) {
	if f.IngressInterface == 0 && f.EgressInterface == 0 {
		return
	}
	remote := !p.opts.Classifier.InLocalNetwork(f.Src)
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.ifs[exporter]
	if m == nil {
		m = map[uint32]*InterfaceStats{}
		p.ifs[exporter] = m
	}
	get := func(idx uint32) *InterfaceStats {
		st := m[idx]
		if st == nil && len(m) < maxInterfacesPerExporter {
			st = &InterfaceStats{Index: idx}
			m[idx] = st
		}
		return st
	}
	if f.IngressInterface != 0 {
		if st := get(f.IngressInterface); st != nil {
			st.FlowsIn++
			st.BytesIn += f.Bytes
			if remote {
				st.RemoteIn++
			}
		}
	}
	if f.EgressInterface != 0 {
		if st := get(f.EgressInterface); st != nil {
			st.FlowsOut++
			st.BytesOut += f.Bytes
		}
	}
}

// Interfaces returns an Exporter's live interface counts, and the interface number most
// likely to be its WAN (0 if none stands out): the one where most Flows from Remote IPs
// come in, if it carries more than half of them.
func (p *Pipeline) Interfaces(exporter netip.Addr) ([]InterfaceStats, uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []InterfaceStats
	var total, best uint64
	var suggested uint32
	for _, st := range p.ifs[exporter] {
		out = append(out, *st)
		total += st.RemoteIn
		if st.RemoteIn > best {
			best, suggested = st.RemoteIn, st.Index
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	if total == 0 || best*2 <= total {
		suggested = 0
	}
	return out, suggested
}
