package flowdatatest

import (
	"fmt"
	"math"
	"net/netip"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// Everything in the suite happens around t0, noon of one UTC day, so that the hours before
// it and the day around it are easy to count. Addresses are the documentation ranges:
// Exporters 192.0.2.x, Remote IPs 198.51.100.x and 203.0.113.x, Local Hosts 192.168.88.x.
var (
	t0       = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	midnight = time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)

	exporter  = netip.MustParseAddr("192.0.2.1")
	exporter2 = netip.MustParseAddr("192.0.2.2")

	phoneMAC   = flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	laptopMAC  = flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 2}
	routerMAC  = flow.MAC{0x00, 0x11, 0x22, 0, 0, 2}
	privateMAC = flow.MAC{0x02, 0, 0, 0, 0, 9}
)

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

func prefix(s string) netip.Prefix {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p
	}
	a := netip.MustParseAddr(s)
	return netip.PrefixFrom(a, a.BitLen())
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// load returns an empty engine with flows written to it.
func load(t *testing.T, newEngine NewEngine, flows ...flow.Flow) flowdata.Store {
	t.Helper()
	s := newEngine(t)
	if len(flows) > 0 {
		must(t, s.Write(ctx, flows))
	}
	return s
}

// outbound is a Flow from Local Host 192.168.88.44 (port 50000) to Remote IP 198.51.100.1
// (port 443, TCP), one packet.
func outbound(start, end time.Time, bytes uint64) flow.Flow {
	return flow.Flow{
		Exporter: exporter, Received: end, ExportTime: end, Start: start, End: end,
		Src: addr("192.168.88.44"), Dst: addr("198.51.100.1"), SrcPort: 50000, DstPort: 443, Protocol: 6, Bytes: bytes, Packets: 1,
		Direction: flow.DirectionOutbound, Local: addr("192.168.88.44"), Peer: addr("198.51.100.1"), LocalPort: 50000, PeerPort: 443,
		Fields: []byte{0},
	}
}

// at is a Flow of Direction dir between Local Host local and Peer peer, whose Peer port is
// port. Inbound Flows have the Peer as their source.
func at(dir flow.Direction, local, peer string, port uint16, start, end time.Time, bytes uint64) flow.Flow {
	f := outbound(start, end, bytes)
	f.Direction = dir
	f.Local, f.Peer, f.PeerPort = addr(local), addr(peer), port
	f.Src, f.Dst, f.SrcPort, f.DstPort = f.Local, f.Peer, f.LocalPort, port
	if dir == flow.DirectionInbound {
		f.Src, f.Dst, f.SrcPort, f.DstPort = f.Peer, f.Local, port, f.LocalPort
	}
	return f
}

func instant(dir flow.Direction, local, peer string, port uint16, when time.Time, bytes uint64) flow.Flow {
	return at(dir, local, peer, port, when, when, bytes)
}

func withMAC(f flow.Flow, mac flow.MAC) flow.Flow {
	f.LocalMAC = mac
	return f
}

func withGeo(f flow.Flow, country string, asn uint32, org string) flow.Flow {
	f.PeerCountry, f.PeerASN, f.PeerASNOrg = country, asn, org
	return f
}

func withDomain(f flow.Flow, domain string) flow.Flow {
	f.Domain = domain
	return f
}

// internal is a Flow from Local Host 192.168.88.44 to Local Host 192.168.88.20 (SSH).
func internal(start, end time.Time, bytes uint64) flow.Flow {
	return at(flow.DirectionInternal, "192.168.88.44", "192.168.88.20", 22, start, end, bytes)
}

func query(when time.Time, client, name string, answers ...string) flowdata.DNSQuery {
	q := flowdata.DNSQuery{Time: when, Source: "a1", Client: addr(client), Name: name, Registrable: name,
		Type: "A", Status: "NOERROR", Upstream: "https://dns.example/dns-query", Elapsed: 12500 * time.Microsecond}
	for _, a := range answers {
		q.Answers = append(q.Answers, addr(a))
	}
	return q
}

// near compares floats that are sums of fractions of bytes.
func near(got, want float64) bool { return math.Abs(got-want) <= 1e-6*math.Max(1, math.Abs(want)) }

// eq reports a difference between got and want, both printed in full.
func eq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got: %s\nwant: %s", what, show(got), show(want))
	}
}

func show(v any) string {
	if p, ok := v.(*time.Time); ok && p != nil {
		return p.String()
	}
	return fmt.Sprintf("%+v", v)
}

func sameTime(t *testing.T, what string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// rows is every row of table t on day, as ExportDay gives them.
func rows(t *testing.T, s flowdata.Store, tb flowdata.Table, day time.Time) []flowdata.Row {
	t.Helper()
	var out []flowdata.Row
	must(t, s.ExportDay(ctx, tb, day, func(b []flowdata.Row) error { out = append(out, b...); return nil }))
	return out
}

func stream(rs []flowdata.Row) flowdata.Rows {
	return func(yield func([]flowdata.Row) error) error { return yield(rs) }
}

// column is the values of the named column of rows of tb.
func column(t *testing.T, tb flowdata.Table, rs []flowdata.Row, name string) []any {
	t.Helper()
	i := slices.Index(flowdata.Columns(tb), name)
	if i < 0 {
		t.Fatalf("%s has no column %s", tb, name)
	}
	out := make([]any, len(rs))
	for j, r := range rs {
		out[j] = r[i]
	}
	return out
}

func sumColumn(t *testing.T, tb flowdata.Table, rs []flowdata.Row, name string) float64 {
	t.Helper()
	var sum float64
	for _, v := range column(t, tb, rs, name) {
		switch n := v.(type) {
		case float64:
			sum += n
		case uint64:
			sum += float64(n)
		case uint32:
			sum += float64(n)
		default:
			t.Fatalf("%s.%s holds %T", tb, name, v)
		}
	}
	return sum
}

// hostItem and friends reduce results to what a case asserts on.
func hostNames(items []flowdata.TopItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Host
	}
	return out
}

func totals(items []flowdata.TopItem) []float64 {
	out := make([]float64, len(items))
	for i, it := range items {
		out[i] = it.TotalBytes
	}
	return out
}

var _ = series.Health{}
