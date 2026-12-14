package clickhouse

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// Each write batch adds its own Rollup rows, and the server merges them later. A read
// before that merge, and one after it, give the same totals.
func TestOverviewReadsCountUnmergedRollupRows(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	mk := func(bytes uint64) flow.Flow {
		return flow.Flow{Exporter: exp, Received: t0, ExportTime: t0, Start: t0, End: t0, Src: netip.MustParseAddr("192.168.88.44"),
			Dst: netip.MustParseAddr("198.51.100.1"), Protocol: 6, DstPort: 443, Bytes: bytes, Packets: 1, Direction: flow.DirectionOutbound,
			Local: netip.MustParseAddr("192.168.88.44"), Peer: netip.MustParseAddr("198.51.100.1"), LocalPort: 40000, PeerPort: 443, Fields: []byte{0}}
	}
	for _, n := range []uint64{100, 200, 300} {
		if err := s.Write(ctx, []flow.Flow{mk(n)}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string) {
		top, err := s.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: t0.Add(-time.Hour), To: t0.Add(time.Hour), Limit: 5})
		if err != nil || len(top.Items) != 1 || top.Items[0].SentBytes != 600 || top.TotalBytes != 600 || top.Count != 1 {
			t.Errorf("%s: Top %+v %v", when, top, err)
		}
		bw, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), MaxPoints: 120})
		if err != nil || bw.Source != flowdata.SourceMinute {
			t.Fatalf("%s: Bandwidth %v %v", when, bw.Source, err)
		}
		var bytes float64
		for _, p := range bw.Points {
			bytes += p.OutboundBps * bw.Step.Seconds() / 8
		}
		if bytes < 599.999 || bytes > 600.001 {
			t.Errorf("%s: Bandwidth counts %v bytes, want 600", when, bytes)
		}
	}
	check("before the merge")
	if err := s.write.Exec(ctx, `OPTIMIZE TABLE `+s.qual("rollup_minute")+` FINAL`); err != nil {
		t.Fatal(err)
	}
	check("after the merge")
}

// Merged Devices and router hops are written into the query as literals.
func TestDeviceExpr(t *testing.T) {
	a, b, r := flow.MAC{2, 0, 0, 0, 0, 1}, flow.MAC{2, 0, 0, 0, 0, 2}, flow.MAC{2, 0, 0, 0, 0, 3}
	if got, want := deviceExpr(flowdata.Devices{}, "m"), `if(m != '' AND 1, m, '')`; got != want {
		t.Errorf("no state: %s", got)
	}
	got := deviceExpr(flowdata.Devices{Routers: []flow.MAC{r}, Merged: map[flow.MAC]flow.MAC{a: b}}, "m")
	want := `if(m != '' AND m NOT IN ('` + r.String() + `'), transform(m, ['` + a.String() + `'], ['` + b.String() + `'], m), '')`
	if got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}
