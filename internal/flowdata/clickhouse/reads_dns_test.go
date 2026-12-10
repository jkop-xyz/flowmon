package clickhouse

import (
	"net/netip"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

var (
	phoneMAC   = flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	privateMAC = flow.MAC{0x02, 0, 0, 0, 0, 9}
	laptopMAC  = flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 2}
)

// instantFlow is a Flow of Local Host local with peer at when, of 100 bytes.
func instantFlow(dir flow.Direction, local, peer string, port uint16, when time.Time, mac flow.MAC) flow.Flow {
	l, p := netip.MustParseAddr(local), netip.MustParseAddr(peer)
	f := flow.Flow{Exporter: exp, Received: when, ExportTime: when, Start: when, End: when, Src: l, Dst: p, SrcPort: 50000, DstPort: port, Protocol: 17,
		Bytes: 100, Packets: 1, Direction: dir, Local: l, Peer: p, LocalPort: 50000, PeerPort: port, LocalMAC: mac, Fields: []byte{0}}
	if dir == flow.DirectionInbound {
		f.Src, f.Dst, f.SrcPort, f.DstPort = p, l, port, 50000
	}
	return f
}

// DNSServers and DNSUses are in the suite's hosts group, which waits for #232, so they are
// checked here with the same Flows.
func TestDNSServersAndUses(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	dns := func(dir flow.Direction, local string, mac flow.MAC, server string, port uint16, when time.Time) flow.Flow {
		return instantFlow(dir, local, server, port, when, mac)
	}
	if err := s.Write(ctx, []flow.Flow{
		dns(flow.DirectionInternal, "192.168.88.44", phoneMAC, "192.168.88.2", 53, t0),
		dns(flow.DirectionInternal, "192.168.88.44", phoneMAC, "192.168.88.2", 53, t0.Add(time.Second)),
		dns(flow.DirectionOutbound, "192.168.88.44", phoneMAC, "198.51.100.53", 53, t0),
		dns(flow.DirectionOutbound, "192.168.88.44", phoneMAC, "198.51.100.54", 853, t0),
		dns(flow.DirectionOutbound, "192.168.88.44", phoneMAC, "198.51.100.54", 443, t0), // HTTPS, not DNS this can tell
		dns(flow.DirectionOutbound, "192.168.88.46", privateMAC, "198.51.100.53", 53, t0),
		dns(flow.DirectionOutbound, "192.168.88.47", laptopMAC, "198.51.100.53", 443, t0),
		dns(flow.DirectionOutbound, "192.168.88.48", flow.MAC{}, "198.51.100.53", 53, t0), // no Device
	}); err != nil {
		t.Fatal(err)
	}
	servers, err := s.DNSServers(ctx, []string{"192.168.88.44"}, t0.Add(-time.Hour), t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var got [][3]any
	for _, d := range servers {
		got = append(got, [3]any{d.Server, d.Port, d.Flows})
	}
	want := [][3]any{{"192.168.88.2", uint16(53), 2}, {"198.51.100.53", uint16(53), 1}, {"198.51.100.54", uint16(853), 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("servers of .44: %v, want the busiest first, then by address: %v", got, want)
	}
	if servers[0].Bytes != 200 || !servers[0].Last.Equal(t0.Add(time.Second)) {
		t.Errorf("bytes and last: %+v", servers[0])
	}
	for _, hosts := range [][]string{{"192.168.88.45"}, nil} {
		if other, err := s.DNSServers(ctx, hosts, t0.Add(-time.Hour), t0.Add(time.Hour)); err != nil || len(other) != 0 {
			t.Errorf("servers of %v: %v %v", hosts, other, err)
		}
	}

	uses, err := s.DNSUses(ctx, t0.Add(-time.Minute), t0.Add(time.Minute), flowdata.Devices{Merged: map[flow.MAC]flow.MAC{privateMAC: phoneMAC}})
	if err != nil {
		t.Fatal(err)
	}
	type use struct {
		MAC    flow.MAC
		Server string
		Port   uint16
		Flows  int
	}
	var gotUses []use
	for _, u := range uses {
		gotUses = append(gotUses, use{u.MAC, u.Server.String(), u.Port, u.Flows})
	}
	// The merged MAC counts as the phone, a Flow with no Device is left out, and the
	// answer is ordered by Device, server and port.
	wantUses := []use{
		{phoneMAC, "192.168.88.2", 53, 2}, {phoneMAC, "198.51.100.53", 53, 2}, {phoneMAC, "198.51.100.54", 853, 1},
	}
	if !slices.Equal(gotUses, wantUses) {
		t.Errorf("uses:\n got %v\nwant %v", gotUses, wantUses)
	}
	if plain, err := s.DNSUses(ctx, t0.Add(-time.Minute), t0.Add(time.Minute), flowdata.Devices{}); err != nil || len(plain) != 4 {
		t.Errorf("uses without merges: %v %v", plain, err)
	}
}
