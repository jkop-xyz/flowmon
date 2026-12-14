package collector

import (
	"net/netip"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/ipfix"
	"github.com/jkop-xyz/flowmon/internal/ipfix/ipfixtest"
)

func TestObservationDomainsAreBounded(t *testing.T) {
	c := New(Options{Gate: gateMap{}, Now: (&clock{now: t0}).Now})
	src := netip.MustParseAddr("192.0.2.50")
	for i := range 2000 {
		m := ipfixtest.NewMessage(uint32(i), 0, t0).TemplateSet(ipfixtest.MikroTikLikeTemplate(256)).Bytes()
		c.HandleDatagram(netip.AddrPortFrom(src, uint16(1024+i)), local, m)
	}
	if n := len(c.Status().Exporters[0].ObservationDomains); n > 64 {
		t.Errorf("a pending Exporter lists %d Observation Domains", n)
	}
	if n := len(c.Summary().Exporters[0].ObservationDomains); n != 0 {
		t.Errorf("a summary lists %d Observation Domains", n)
	}
}

func TestKeptTemplatesDecodeOnApproval(t *testing.T) {
	for _, viaDecided := range []bool{true, false} {
		sink := &sinkRecorder{}
		gate := gateMap{}
		c := New(Options{Gate: gate, Sink: sink, Now: (&clock{now: t0}).Now})
		c.HandleDatagram(router, local, mikrotikMessage(0, true))
		gate[router.Addr()] = AdmitAccept
		if viaDecided {
			c.Decided(router.Addr())
		}
		c.HandleDatagram(router, local, mikrotikMessage(1, false)) // data only
		if n := sink.count(router.Addr()); n != 1 {
			t.Errorf("approved by decision %v: %d records", viaDecided, n)
		}
	}
}

// staleGate approves an Exporter while a datagram that was judged pending is on its way.
type staleGate struct {
	c                 *Collector
	approved, trigger bool
}

func (g *staleGate) Admission(a netip.Addr) Admission {
	if g.trigger {
		g.trigger, g.approved = false, true
		g.c.Decided(a)
		return AdmitPending
	}
	if g.approved {
		return AdmitAccept
	}
	return AdmitPending
}

func TestApprovalDuringADatagramKeepsTemplates(t *testing.T) {
	sink := &sinkRecorder{}
	g := &staleGate{}
	c := New(Options{Gate: g, Sink: sink, Now: (&clock{now: t0}).Now})
	g.c = c
	c.HandleDatagram(router, local, mikrotikMessage(0, true))
	g.trigger = true
	c.HandleDatagram(router, local, mikrotikMessage(1, false)) // judged pending before the approval
	c.HandleDatagram(router, local, mikrotikMessage(2, false))
	if n := sink.count(router.Addr()); n != 1 {
		t.Errorf("%d records after approval, want the data decoded with the kept Template", n)
	}
}

func TestApprovalClearsTemplateLimitDeviations(t *testing.T) {
	gate := gateMap{}
	c := New(Options{Gate: gate, Now: (&clock{now: t0}).Now})
	src := netip.MustParseAddrPort("192.0.2.51:40000")
	c.HandleDatagram(src, local, templatesMessage(0, 40))
	kinds := func() map[string]uint64 {
		out := map[string]uint64{}
		for _, d := range c.Status().Exporters[0].Deviations {
			out[d.Kind] = d.Count
		}
		return out
	}
	if kinds()[string(ipfix.DevTooManyTemplates)] == 0 {
		t.Fatalf("pending: %v", kinds())
	}
	gate[src.Addr()] = AdmitAccept
	c.Decided(src.Addr())
	if n, ok := kinds()[string(ipfix.DevTooManyTemplates)]; ok {
		t.Errorf("%d Template limit deviations from before approval are still counted", n)
	}
}
