package flowdata

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// DeviceQuery asks which traffic in [From, To) counts as a Device's.
type DeviceQuery struct {
	MAC flow.MAC
	// Devices is the state the Devices list counts by.
	Devices  Devices
	From, To time.Time
	// Exporter, when set, keeps the traffic of one Exporter, as in the list.
	Exporter netip.Addr
}

// Rollups validates q and says which Rollups it is read from: those the Devices list reads
// for the same range. An engine passes itself as h.
func (q DeviceQuery) Rollups(ctx context.Context, h Holder) (g Granularity, from, to time.Time, err error) {
	return HostQuery{From: q.From, To: q.To}.Rollups(ctx, h)
}

// DeviceTraffic says which traffic in a range counts as a Device's, by the rule of the
// Devices list (TopDevices): traffic with one of its MACs, and traffic without a MAC on an
// address no other Device had in the range. Every read of a Device's page takes it, so they
// all count the same traffic. Store.DeviceTraffic returns one.
type DeviceTraffic struct {
	// MACs are the Device's own, first, and those merged into it.
	MACs []string
	// NoMAC are the MACs that count as none: router hops.
	NoMAC []string
	// Addresses are the Local Hosts it had, sorted.
	Addresses []string
	// Sole are the Addresses whose traffic without a MAC is its own. It is empty for a MAC
	// that is no Device: a router hop, or one merged into a Device. Its page shows the traffic
	// that carries the MAC, and the list counts the rest elsewhere.
	Sole []string
	// Shared are the Addresses another Device had in the range too. Remote IP lists and DNS
	// Queries know no MAC, so on these addresses they hold the other Device's as well.
	Shared []SharedAddress
}

// Candidates are the values of a MAC column its traffic can have: its MACs, and, when it has
// Sole addresses, no MAC (an empty string) and those that count as none. A row with one of
// them is the Device's when the MAC is in MACs or the address in Sole.
func (t DeviceTraffic) Candidates() []string {
	if len(t.Sole) == 0 {
		return t.MACs
	}
	return slices.Concat(t.MACs, []string{""}, t.NoMAC)
}

// SharedAddress is an address of a Device that others had in the same range.
type SharedAddress struct {
	Address string `json:"address"`
	// Devices are the others' MACs, sorted.
	Devices []string `json:"devices"`
}

// AddressMACs are the MACs seen on an address in a range.
type AddressMACs struct {
	Address string
	MACs    []string
}

// Owners lists the MACs whose traffic is the Device's: its own, and those merged into it.
// A router hop counts as no MAC even when it is merged, except on its own page.
func (q DeviceQuery) Owners() []string {
	macs := []string{q.MAC.String()}
	for m, into := range q.Devices.Merged {
		if into == q.MAC && m != q.MAC && !slices.Contains(q.Devices.Routers, m) {
			macs = append(macs, m.String())
		}
	}
	slices.Sort(macs[1:])
	return macs
}

// Traffic applies the rule to what an engine read: every address one of q.Owners was on in
// the range, with all the MACs seen there.
func (q DeviceQuery) Traffic(seen []AddressMACs) DeviceTraffic {
	t := DeviceTraffic{MACs: q.Owners(), Addresses: []string{}}
	routers := make(map[string]bool, len(q.Devices.Routers))
	for _, m := range q.Devices.Routers {
		if m != q.MAC {
			t.NoMAC = append(t.NoMAC, m.String())
		}
		routers[m.String()] = true
	}
	slices.Sort(t.NoMAC)
	merged := make(map[string]string, len(q.Devices.Merged))
	for m, into := range q.Devices.Merged {
		merged[m.String()] = into.String()
	}
	device := func(mac string) string { return cmp.Or(merged[mac], mac) }
	self := q.MAC.String()
	isDevice := !routers[self] && device(self) == self
	for _, s := range seen {
		t.Addresses = append(t.Addresses, s.Address)
		var others []string
		for _, m := range s.MACs {
			if m != "" && !routers[m] && device(m) != device(self) {
				others = append(others, device(m))
			}
		}
		slices.Sort(others)
		others = slices.Compact(others)
		switch {
		case len(others) > 0:
			t.Shared = append(t.Shared, SharedAddress{Address: s.Address, Devices: others})
		case isDevice:
			t.Sole = append(t.Sole, s.Address)
		}
	}
	slices.Sort(t.Addresses)
	slices.Sort(t.Sole)
	slices.SortFunc(t.Shared, func(a, b SharedAddress) int { return cmp.Compare(a.Address, b.Address) })
	return t
}
