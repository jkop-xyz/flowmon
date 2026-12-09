package flowstore

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

func TestSearchableDevicesLeaveOutRoutersAndMergedMACs(t *testing.T) {
	s := open(t)
	router := flow.MAC{0x02, 0, 0x5e, 0, 0, 0x01}
	flows := []flow.Flow{
		withDevice(mkFlow(flow.DirectionOutbound, t0, t0, 1), "192.168.88.10", phoneMAC),
		withDevice(mkFlow(flow.DirectionOutbound, t0.Add(time.Minute), t0.Add(time.Minute), 1), "192.168.88.11", phoneMAC),
		withDevice(mkFlow(flow.DirectionOutbound, t0, t0, 1), "192.168.88.20", laptopMAC),
		withDevice(mkFlow(flow.DirectionOutbound, t0, t0, 1), "192.168.88.1", router),
	}
	if err := s.Write(ctx, flows); err != nil {
		t.Fatal(err)
	}
	if err := s.AddRouterMAC(ctx, RouterMAC{MAC: router, Exporter: exporter, Reason: "test", Since: t0}); err != nil {
		t.Fatal(err)
	}
	got, err := s.SearchableDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].MAC != phoneMAC || got[0].Address != netip.MustParseAddr("192.168.88.11") || got[1].MAC != laptopMAC {
		t.Fatalf("devices, newest first, by their last address: %+v", got)
	}
	if err := s.MergeDevice(ctx, laptopMAC, phoneMAC, "manual", t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SearchableDevices(ctx); len(got) != 1 || got[0].MAC != phoneMAC {
		t.Errorf("after the merge: %+v", got)
	}
	macs, err := s.DevicesUsingAddressText(ctx, "88.10")
	if err != nil || len(macs) != 1 || macs[0] != phoneMAC.String() {
		t.Errorf("an address it used before: %v %v", macs, err)
	}
}

func TestSeenRemote(t *testing.T) {
	s := open(t)
	f := remoteFlow("198.51.100.9", t0, t0, 500)
	f.PeerCountry, f.PeerASN, f.PeerASNOrg = "NL", 64500, "Example Networks"
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildTopRemote(ctx, t0.Add(2*time.Hour), 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.SeenRemote(ctx, netip.MustParseAddr("198.51.100.9"))
	if err != nil || !ok || got.Country != "NL" || got.ASN != 64500 || got.ASNOrg != "Example Networks" {
		t.Errorf("a Peer: %+v %v %v", got, ok, err)
	}
	if _, ok, err := s.SeenRemote(ctx, netip.MustParseAddr("198.51.100.10")); ok || err != nil {
		t.Errorf("an address never seen: %v %v", ok, err)
	}
}

func TestSearchDomainsAndASNs(t *testing.T) {
	s := open(t)
	if n, err := s.BuildDomainRollups(ctx, t0); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	flows := []flow.Flow{
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 1000, "192.168.88.10", "www.example.net", phoneMAC),
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 9000, "192.168.88.10", "cdn.example.org", phoneMAC),
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 100, "192.168.88.10", "myexample.com", phoneMAC),
		domainFlow(flow.DirectionOutbound, t0.Add(time.Minute), 5, "192.168.88.10", "", phoneMAC),
	}
	for i := range flows {
		flows[i].PeerASN, flows[i].PeerASNOrg = 64500+uint32(i), []string{"Example Networks", "Sample Hosting", "Exampleco", ""}[i]
	}
	if err := s.Write(ctx, flows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Registrable Domains, an exact or prefix match first, then the busiest.
	got, err := s.SearchDomains(ctx, "example", 10)
	if err != nil || len(got) != 3 || got[0].Domain != "example.org" || got[1].Domain != "example.net" || got[2].Domain != "myexample.com" || got[0].Bytes != 9000 {
		t.Errorf("domains: %+v %v", got, err)
	}
	if got, _ := s.SearchDomains(ctx, "example", 1); len(got) != 1 {
		t.Errorf("limit: %+v", got)
	}
	if got, _ := s.SearchDomains(ctx, "nothing", 10); len(got) != 0 {
		t.Errorf("no match: %+v", got)
	}

	owners := s.SearchASNs("example", 10)
	if len(owners) != 2 || owners[0].Name != "Example Networks" || owners[1].Name != "Exampleco" {
		t.Errorf("by name, a prefix match first: %+v", owners)
	}
	if got := s.SearchASNs("AS64501", 10); len(got) != 1 || got[0].Name != "Sample Hosting" {
		t.Errorf("by number: %+v", got)
	}
	if got := s.SearchASNs("64501", 10); len(got) != 1 {
		t.Errorf("by bare number: %+v", got)
	}
}
