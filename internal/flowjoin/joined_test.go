package flowjoin_test

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// A phone whose traffic two Exporters see, only one of them with MACs, is one Device. A host
// at an address no Device had lately has none.
func TestDNSWithoutAMACIsTheDevicesThatHasTheAddress(t *testing.T) {
	ctx := context.Background()
	s, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "flows.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	phone, private := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 0x44}, flow.MAC{0x02, 0, 0, 0, 0, 0x46}
	dns := func(host string, mac flow.MAC, at time.Time) flow.Flow {
		return flow.Flow{Exporter: netip.MustParseAddr("192.168.88.1"), Start: at, End: at, Direction: flow.DirectionOutbound,
			Local: netip.MustParseAddr(host), LocalMAC: mac, Peer: netip.MustParseAddr("198.51.100.53"), PeerPort: 53, Protocol: 17, Bytes: 100, Packets: 1}
	}
	if err := s.Write(ctx, []flow.Flow{
		dns("192.168.88.46", private, t0.Add(-2*time.Hour)),
		dns("192.168.88.47", phone, t0.Add(-48*time.Hour)),
		dns("192.168.88.46", flow.MAC{}, t0), dns("192.168.88.47", flow.MAC{}, t0), dns("192.168.88.48", flow.MAC{}, t0),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.State().MergeDevice(ctx, private, phone, "auto", t0); err != nil {
		t.Fatal(err)
	}
	uses, err := s.Joined.DNSUses(ctx, t0.Add(-15*time.Minute), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]flow.MAC{}
	for _, u := range uses {
		got[u.Host.String()] = u.MAC
	}
	want := map[string]flow.MAC{"192.168.88.46": phone, "192.168.88.47": {}, "192.168.88.48": {}}
	for host, mac := range want {
		if m, ok := got[host]; !ok || m != mac {
			t.Errorf("%s is %v (%v), want %v", host, m, ok, mac)
		}
	}
}
