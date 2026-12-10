package clickhouse

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// The suite's case for raw Flows and lists also reads Flows and Top, which later tickets
// add; this is its Remote IP half.
func TestRemoteFromRawFlowsAndLists(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	t0 := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	now := t0.Add(48 * time.Hour)
	flowAt := func(dir flow.Direction, local, peer string, when time.Time, bytes uint64) flow.Flow {
		l, p := netip.MustParseAddr(local), netip.MustParseAddr(peer)
		f := flow.Flow{Exporter: netip.MustParseAddr("192.0.2.1"), Received: when, ExportTime: when, Start: when, End: when, Src: l, Dst: p,
			SrcPort: 50000, DstPort: 443, Protocol: 6, Bytes: bytes, Packets: 1, Direction: dir, Local: l, Peer: p, LocalPort: 50000, PeerPort: 443, Fields: []byte{0}}
		if dir == flow.DirectionInbound {
			f.Src, f.Dst, f.SrcPort, f.DstPort = p, l, 443, 50000
		}
		return f
	}
	var fs []flow.Flow
	for _, when := range []time.Time{t0.Add(10 * time.Minute), t0.Add(24*time.Hour + 10*time.Minute), now.Add(-3 * time.Minute)} {
		fs = append(fs, flowAt(flow.DirectionOutbound, "192.168.88.44", "198.51.100.8", when, 3000),
			flowAt(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", when, 1000), flowAt(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", when, 1000))
	}
	fs = append(fs, flowAt(flow.DirectionOutbound, "192.168.88.44", "198.51.100.1", now.Add(-2*time.Minute), 10),
		flowAt(flow.DirectionInbound, "192.168.88.50", "198.51.100.8", now.Add(-3*time.Minute), 400),
		flowAt(flow.DirectionInternal, "192.168.88.44", "192.168.88.20", now.Add(-time.Minute), 99999))
	if err := s.Write(ctx, fs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildTopRemote(ctx, now, 5*time.Minute); err != nil {
		t.Fatal(err)
	}

	short, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(short.Items) != 2 || short.Items[0].RemoteIP != "198.51.100.8" || short.Items[0].TotalBytes != 3400 || short.Items[0].LocalHosts != 2 ||
		short.Items[1].Flows != 3 || short.Source != flowdata.SourceRaw || short.Approximate || short.TotalBytes != 5410 || short.Count != 2 {
		t.Errorf("last hour %+v", short)
	}
	one, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now, Limit: 1})
	if err != nil || len(one.Items) != 1 || one.Count != 2 {
		t.Errorf("limit 1 keeps the count: %+v %v", one, err)
	}
	byFlows, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now, Sort: flowdata.RemoteSortFlows})
	if err != nil || byFlows.Items[0].RemoteIP != "198.51.100.1" {
		t.Errorf("by Flows: %+v %v", byFlows, err)
	}
	long, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: now, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if long.Source != flowdata.SourceHour || !long.Approximate || long.TotalBytes != 15410 || long.Items[0].Flows != 4 || long.ListsFrom == nil {
		t.Errorf("three days %+v", long)
	}
	d, err := s.RemoteIP(ctx, netip.MustParseAddr("198.51.100.8"), flowdata.RemoteQuery{From: t0.Add(-time.Hour), To: now, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if d.SentBytes != 9000 || d.ReceivedBytes != 400 || d.Flows != 4 || len(d.LocalHosts) != 2 || d.LocalHosts[0].Host != "192.168.88.44" {
		t.Errorf("detail %+v", d)
	}
	none, err := s.RemoteIP(ctx, netip.MustParseAddr("198.51.100.99"), flowdata.RemoteQuery{From: now.Add(-time.Hour), To: now, Now: now})
	if err != nil || none.SentBytes+none.ReceivedBytes != 0 || len(none.LocalHosts) != 0 {
		t.Errorf("unknown %+v %v", none, err)
	}
}
