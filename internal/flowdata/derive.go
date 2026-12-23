package flowdata

import (
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// This file is how a Flow becomes a row of TableFlows and back, and which rows of the
// Rollup and Domain Rollup tables a Flow adds. They are engine-independent, so
// reprocessing can rewrite days through the day operations of any engine.

func addrValue(a netip.Addr) any {
	if !a.IsValid() {
		return nil
	}
	return a.String()
}

// FlowRow is a Flow as a row of TableFlows.
func FlowRow(f *flow.Flow) Row {
	return Row{
		f.Exporter.String(), f.ObservationDomain, f.Received.UTC(), f.ExportTime.UTC(), f.Start.UTC(), f.End.UTC(), f.TimeEstimated,
		f.Src.String(), f.Dst.String(), f.SrcPort, f.DstPort, f.Protocol,
		addrValue(f.PostNATSrc), addrValue(f.PostNATDst), f.PostNATSrcPort, f.PostNATDstPort,
		f.Bytes, f.Packets, f.IngressInterface, f.EgressInterface,
		uint8(f.Direction), addrValue(f.Local), f.LocalIsExporterHost, addrValue(f.Peer), f.LocalPort, f.PeerPort,
		f.Fields, f.PeerCountry, f.PeerASN, f.SamplingRate, f.LocalMAC.String(), f.PeerMAC.String(), f.Domain,
	}
}

func str(v any) string { s, _ := v.(string); return s }

func addr(v any) netip.Addr {
	a, _ := netip.ParseAddr(str(v))
	return a
}

func num[T uint8 | uint16 | uint32 | uint64](v any) T { n, _ := v.(T); return n }

func boolean(v any) bool { b, _ := v.(bool); return b }

func utc(v any) time.Time { t, _ := v.(time.Time); return t.UTC() }

// FlowFromRow is the Flow a row of TableFlows holds.
func FlowFromRow(r Row) flow.Flow {
	var f flow.Flow
	f.Exporter, f.ObservationDomain = addr(r[0]), num[uint32](r[1])
	f.Received, f.ExportTime, f.Start, f.End = utc(r[2]), utc(r[3]), utc(r[4]), utc(r[5])
	f.TimeEstimated = boolean(r[6])
	f.Src, f.Dst = addr(r[7]), addr(r[8])
	f.SrcPort, f.DstPort, f.Protocol = num[uint16](r[9]), num[uint16](r[10]), num[uint8](r[11])
	f.PostNATSrc, f.PostNATDst = addr(r[12]), addr(r[13])
	f.PostNATSrcPort, f.PostNATDstPort = num[uint16](r[14]), num[uint16](r[15])
	f.Bytes, f.Packets = num[uint64](r[16]), num[uint64](r[17])
	f.IngressInterface, f.EgressInterface = num[uint32](r[18]), num[uint32](r[19])
	f.Direction = flow.Direction(num[uint8](r[20]))
	f.Local, f.LocalIsExporterHost, f.Peer = addr(r[21]), boolean(r[22]), addr(r[23])
	f.LocalPort, f.PeerPort = num[uint16](r[24]), num[uint16](r[25])
	f.Fields, _ = r[26].([]byte)
	f.PeerCountry, f.PeerASN, f.SamplingRate = str(r[27]), num[uint32](r[28]), num[uint32](r[29])
	f.LocalMAC, _ = flow.ParseMAC(str(r[30]))
	f.PeerMAC, _ = flow.ParseMAC(str(r[31]))
	f.Domain = str(r[32])
	return f
}

// RollupAcc adds up the Rollup rows of Flows batch by batch, so a day's rows can be
// written once its Flows have all been seen. It is safe for concurrent use: reprocessing
// adds what it reads while ingest adds what it writes.
type RollupAcc struct {
	g         Granularity
	minBucket time.Time

	mu   sync.Mutex
	days map[time.Time]map[rollup.Key]*rollup.Measures
	// closed are the days whose rows are written, which take no more.
	closed map[time.Time]bool
}

// NewRollupAcc starts adding rows for Rollups of g, skipping buckets before minBucket.
func NewRollupAcc(g Granularity, minBucket time.Time) *RollupAcc {
	return &RollupAcc{g: g, minBucket: minBucket, days: map[time.Time]map[rollup.Key]*rollup.Measures{}, closed: map[time.Time]bool{}}
}

// Add adds the contributions of flows, except to closed days.
func (a *RollupAcc) Add(flows []flow.Flow) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range flows {
		for _, r := range rollup.Contributions(&flows[i], a.g.Bucket()) {
			day := r.Key.Bucket.UTC().Truncate(24 * time.Hour)
			if r.Key.Bucket.Before(a.minBucket) || a.closed[day] {
				continue
			}
			agg := a.days[day]
			if agg == nil {
				agg = map[rollup.Key]*rollup.Measures{}
				a.days[day] = agg
			}
			m := agg[r.Key]
			if m == nil {
				m = &rollup.Measures{}
				agg[r.Key] = m
			}
			m.Add(r.Measures)
		}
	}
}

// Days lists the days that have rows and are before cut.
func (a *RollupAcc) Days(cut time.Time) []time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []time.Time
	for d := range a.days {
		if d.Before(cut) {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, time.Time.Compare)
	return out
}

// Closed reports whether day is closed.
func (a *RollupAcc) Closed(day time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed[day]
}

// Take removes and returns the rows of day added since the last Take. With last, the day
// is closed: what is added to it from then on is ignored.
func (a *RollupAcc) Take(day time.Time, last bool) []Row {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Row, 0, len(a.days[day]))
	for k, m := range a.days[day] {
		out = append(out, Row{k.Bucket, k.Exporter, k.LocalHost, k.LocalIsExporterHost, uint8(k.PeerKind), k.PeerLocalHost,
			k.PeerASN, k.PeerCountry, k.Protocol, k.ServicePort, m.BytesRx, m.BytesTx, m.PacketsRx, m.PacketsTx, m.Flows,
			m.EstimatedRx, m.EstimatedTx, k.LocalMAC})
	}
	delete(a.days, day)
	if last {
		a.closed[day] = true
	}
	return out
}
