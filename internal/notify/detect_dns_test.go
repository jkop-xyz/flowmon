package notify

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

var (
	adguardAddr = netip.MustParseAddr("192.168.88.2")
	routerAddr  = netip.MustParseAddr("192.168.88.1")
	phoneAddr   = netip.MustParseAddr("192.168.88.44")
	otherDNS    = netip.MustParseAddr("198.51.100.53")
	phone       = flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 0x44}
)

// bypassRig checks the DNS bypass detector against the DNS that uses says each host sent.
type bypassRig struct {
	*rig
	d    *DNSBypassDetector
	good *sink
	uses func(now time.Time) []flowdata.DNSUse
}

func newBypassRig(t *testing.T) *bypassRig {
	t.Helper()
	good := newSink(t, 200)
	b := &bypassRig{rig: newRig(t, "", good), good: good}
	b.d = b.detector()
	return b
}

// step moves the clock on by d, checks and sends what is due.
func (b *bypassRig) step(t *testing.T, d time.Duration) {
	t.Helper()
	b.clock.Advance(d)
	if err := b.d.Check(context.Background(), b.clock.Now()); err != nil {
		t.Fatal(err)
	}
	b.eng.Deliver(context.Background())
}

// setRule switches the bypass Rule on or off.
func (b *bypassRig) setRule(t *testing.T, on bool) {
	t.Helper()
	if _, err := b.eng.UpdateRule(context.Background(), string(TemplateDNSBypass), RuleUpdate{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
}

func (b *bypassRig) always(host netip.Addr, mac flow.MAC, servers ...netip.Addr) {
	b.uses = func(now time.Time) []flowdata.DNSUse {
		var out []flowdata.DNSUse
		for _, s := range servers {
			out = append(out, dnsUse(host, mac, s, now))
		}
		return out
	}
}

// days lists the days the Events are on, oldest first.
func days(evs []EventView) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Time.UTC().Format("2006-01-02"))
	}
	slices.Reverse(out)
	return out
}

func TestABypassThatGoesOnIsInActivityEachDayAndSentOnce(t *testing.T) {
	for name, who := range map[string]struct {
		mac     flow.MAC
		subject string
	}{"a Device": {phone, phone.String()}, "a Local Host without a known MAC": {flow.MAC{}, phoneAddr.String()}} {
		t.Run(name, func(t *testing.T) {
			b := newBypassRig(t)
			b.always(phoneAddr, who.mac, otherDNS)
			for range 3 * 24 * 2 { // three days from 09:00
				b.step(t, 30*time.Minute)
			}
			evs := b.events(t)
			eq(t, days(evs), []string{"2026-12-07", "2026-12-08", "2026-12-09", "2026-12-10"})
			for _, e := range evs {
				if e.Subject != who.subject || !strings.Contains(e.Body, otherDNS.String()) {
					t.Errorf("event about %q: %q; want one about %s that names %s", e.Subject, e.Body, who.subject, otherDNS)
				}
			}
			if n := len(b.good.titles()); n != 1 {
				t.Errorf("messages = %q, want only the first Event's", b.good.titles())
			}
		})
	}
}

func TestSwitchingTheBypassRuleOnReportsWhatIsGoingOn(t *testing.T) {
	b := newBypassRig(t)
	b.setRule(t, false)
	b.always(phoneAddr, phone, otherDNS)
	b.step(t, time.Minute)
	b.step(t, time.Minute)
	eq(t, days(b.events(t)), nil)
	b.setRule(t, true)
	b.step(t, time.Minute)
	eq(t, days(b.events(t)), []string{"2026-12-07"})
	b.step(t, BatchWindow)
	if n := len(b.good.titles()); n != 1 {
		t.Errorf("messages = %q, want one", b.good.titles())
	}
}

func TestADeviceWithManyServersIsOneEvent(t *testing.T) {
	b := newBypassRig(t)
	var servers []netip.Addr
	for i := range 15 {
		servers = append(servers, netip.MustParseAddr(fmt.Sprintf("198.51.100.%d", 100+i)))
	}
	b.always(phoneAddr, phone, servers...)
	b.step(t, time.Minute)
	b.step(t, time.Minute)
	evs := b.events(t)
	if len(evs) != 1 {
		t.Fatalf("%d Events, want one", len(evs))
	}
	if !strings.Contains(evs[0].Body, "198.51.100.100") || !strings.Contains(evs[0].Body, "5 more") {
		t.Errorf("body = %q; want it to name servers and count the rest", evs[0].Body)
	}
}

func (b *bypassRig) detector() *DNSBypassDetector {
	return &DNSBypassDetector{State: b.store, Emit: b.eng,
		Sources:    func(context.Context) map[netip.Addr]bool { return map[netip.Addr]bool{adguardAddr: true} },
		IsExporter: func(a netip.Addr) bool { return a == routerAddr },
		Uses: func(context.Context, time.Time, time.Time) ([]flowdata.DNSUse, error) {
			return b.uses(b.clock.Now()), nil
		},
		Name: func(_ context.Context, m flow.MAC) DeviceRef { return DeviceRef{MAC: m.String(), Name: "Phone"} }}
}

func dnsUse(host netip.Addr, mac flow.MAC, server netip.Addr, last time.Time) flowdata.DNSUse {
	return flowdata.DNSUse{MAC: mac, Server: server, Port: 53, Flows: 4, Last: last}
}
