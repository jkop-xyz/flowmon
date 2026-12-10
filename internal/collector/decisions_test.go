package collector

import (
	"net/netip"
	"testing"
)

func TestDecisionsApplyAtOnce(t *testing.T) {
	gate := gateMap{}
	c := New(Options{Gate: gate, MaxPending: 1, NewExportersPerMinute: 100, Now: (&clock{now: t0}).Now})
	a, b, d := netip.MustParseAddrPort("192.0.2.21:4000"), netip.MustParseAddrPort("192.0.2.22:4000"), netip.MustParseAddrPort("192.0.2.23:4000")
	c.HandleDatagram(a, local, mikrotikMessage(0, true))

	// Ignoring a Pending Exporter frees its slot and drops its Templates.
	gate[a.Addr()] = AdmitIgnore
	c.Decided(a.Addr())
	c.HandleDatagram(b, local, mikrotikMessage(0, true))
	st := c.Status()
	if len(st.Exporters) != 2 || st.Exporters[0].Approval != "ignored" || len(st.Exporters[0].Templates) != 0 || st.Exporters[1].Approval != "pending" {
		t.Fatalf("after ignoring: %+v", st.Exporters)
	}

	// Deleting a Pending Exporter forgets it, so another one fits.
	c.Decided(b.Addr())
	c.HandleDatagram(d, local, mikrotikMessage(0, true))
	st = c.Status()
	if len(st.Exporters) != 2 || st.Exporters[1].Address != "192.0.2.23" || st.DroppedOverPendingLimit != 0 {
		t.Errorf("after deleting: %+v, %d dropped", st.Exporters, st.DroppedOverPendingLimit)
	}
}
