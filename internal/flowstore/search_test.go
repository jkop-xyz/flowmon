package flowstore

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// seenAt is a Flow that shows a Device using an address at a time.
func seenAt(mac flow.MAC, address string, at time.Time) flow.Flow {
	return flow.Flow{Direction: flow.DirectionOutbound, Local: netip.MustParseAddr(address), LocalMAC: mac, End: at}
}

func TestSearchableDevicesLeaveOutRoutersAndMergedMACs(t *testing.T) {
	s := open(t)
	phoneMAC := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	laptopMAC := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 2}
	router := flow.MAC{0x02, 0, 0x5e, 0, 0, 0x01}
	if err := s.SaveDeviceAddresses(ctx, []flow.Flow{
		seenAt(phoneMAC, "192.168.88.10", t0),
		seenAt(phoneMAC, "192.168.88.11", t0.Add(time.Minute)),
		seenAt(laptopMAC, "192.168.88.20", t0),
		seenAt(router, "192.168.88.1", t0),
	}); err != nil {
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
