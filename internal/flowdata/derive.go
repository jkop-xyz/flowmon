package flowdata

import (
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/domains"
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
// written once its Flows have all been seen.
type RollupAcc struct {
	g         Granularity
	minBucket time.Time
	agg       map[rollup.Key]*rollup.Measures
}

// NewRollupAcc starts adding rows for Rollups of g, skipping buckets before minBucket.
func NewRollupAcc(g Granularity, minBucket time.Time) *RollupAcc {
	return &RollupAcc{g: g, minBucket: minBucket, agg: map[rollup.Key]*rollup.Measures{}}
}

// Add adds the contributions of flows.
func (a *RollupAcc) Add(flows []flow.Flow) {
	for i := range flows {
		for _, r := range rollup.Contributions(&flows[i], a.g.Bucket()) {
			if r.Key.Bucket.Before(a.minBucket) {
				continue
			}
			m := a.agg[r.Key]
			if m == nil {
				m = &rollup.Measures{}
				a.agg[r.Key] = m
			}
			m.Add(r.Measures)
		}
	}
}

// Take removes and returns the rows of buckets on days before cut, by day.
func (a *RollupAcc) Take(cut time.Time) map[time.Time][]Row {
	out := map[time.Time][]Row{}
	for k, m := range a.agg {
		day := k.Bucket.UTC().Truncate(24 * time.Hour)
		if !day.Before(cut) {
			continue
		}
		out[day] = append(out[day], Row{k.Bucket, k.Exporter, k.LocalHost, k.LocalIsExporterHost, uint8(k.PeerKind), k.PeerLocalHost,
			k.PeerASN, k.PeerCountry, k.Protocol, k.ServicePort, m.BytesRx, m.BytesTx, m.PacketsRx, m.PacketsTx, m.Flows,
			m.EstimatedRx, m.EstimatedTx, k.LocalMAC})
		delete(a.agg, k)
	}
	return out
}

// DomainAcc is RollupAcc for Domain Rollups.
type DomainAcc struct {
	g         Granularity
	minBucket time.Time
	agg       map[domainKey]*rollup.Measures
}

type domainKey struct {
	bucket                                time.Time
	exporter, localHost, mac, registrable string
}

// NewDomainAcc starts adding rows for Domain Rollups of g, skipping buckets before minBucket.
func NewDomainAcc(g Granularity, minBucket time.Time) *DomainAcc {
	return &DomainAcc{g: g, minBucket: minBucket, agg: map[domainKey]*rollup.Measures{}}
}

// Add adds the contributions of flows.
func (a *DomainAcc) Add(flows []flow.Flow) {
	for i := range flows {
		f := &flows[i]
		reg := domains.Registrable(f.Domain)
		for _, r := range rollup.Contributions(f, a.g.Bucket()) {
			if r.Key.Bucket.Before(a.minBucket) {
				continue
			}
			k := domainKey{r.Key.Bucket, r.Key.Exporter, r.Key.LocalHost, r.Key.LocalMAC, reg}
			m := a.agg[k]
			if m == nil {
				m = &rollup.Measures{}
				a.agg[k] = m
			}
			m.BytesRx += r.BytesRx
			m.BytesTx += r.BytesTx
			m.PacketsRx += r.PacketsRx
			m.PacketsTx += r.PacketsTx
			m.Flows += r.Flows
		}
	}
}

// Take removes and returns the rows of buckets on days before cut, by day.
func (a *DomainAcc) Take(cut time.Time) map[time.Time][]Row {
	out := map[time.Time][]Row{}
	for k, m := range a.agg {
		day := k.bucket.UTC().Truncate(24 * time.Hour)
		if !day.Before(cut) {
			continue
		}
		out[day] = append(out[day], Row{k.bucket, k.exporter, k.localHost, k.mac, k.registrable, m.BytesRx, m.BytesTx, m.PacketsRx, m.PacketsTx, m.Flows})
		delete(a.agg, k)
	}
	return out
}
