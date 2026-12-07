package flowstore

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

func dnsFlow(mac flow.MAC, server string, port uint16, at time.Time) flow.Flow {
	f := withDevice(mkFlow(flow.DirectionOutbound, at, at, 90), "192.168.10.44", mac)
	f.Peer, f.Dst, f.PeerPort, f.DstPort = netip.MustParseAddr(server), netip.MustParseAddr(server), port, port
	return f
}

// DNS Uses count a Device's DNS per server, take merged MACs as the Device they belong to,
// and leave out other ports and Flows with no Device.
func TestDNSUsesPerDeviceAndServer(t *testing.T) {
	s := open(t)
	private := flow.MAC{0x02, 0, 0, 0, 0, 9}
	if err := s.Write(ctx, []flow.Flow{
		dnsFlow(phoneMAC, "8.8.8.8", 53, t0),
		dnsFlow(phoneMAC, "8.8.8.8", 53, t0.Add(time.Second)),
		dnsFlow(phoneMAC, "9.9.9.9", 853, t0),
		dnsFlow(private, "8.8.8.8", 53, t0),
		dnsFlow(laptopMAC, "8.8.8.8", 443, t0),
		dnsFlow(flow.MAC{}, "8.8.8.8", 53, t0),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.MergeDevice(ctx, private, phoneMAC, "auto", t0); err != nil {
		t.Fatal(err)
	}
	got, err := s.DNSUses(ctx, t0.Add(-time.Minute), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	type key struct {
		mac    flow.MAC
		server string
		port   uint16
	}
	counts := map[key]int{}
	for _, u := range got {
		counts[key{u.MAC, u.Server.String(), u.Port}] = u.Flows
	}
	want := map[key]int{{phoneMAC, "8.8.8.8", 53}: 3, {phoneMAC, "9.9.9.9", 853}: 1}
	if len(counts) != len(want) {
		t.Fatalf("uses = %v, want %v", counts, want)
	}
	for k, n := range want {
		if counts[k] != n {
			t.Errorf("uses = %v, want %v", counts, want)
		}
	}
}
