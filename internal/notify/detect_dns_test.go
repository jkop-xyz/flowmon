package notify

import (
	"context"
	"errors"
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
	if len(evs[0].Servers) != 15 {
		t.Errorf("servers = %q, want all 15", evs[0].Servers)
	}
	if !strings.Contains(evs[0].Body, "198.51.100.100") || !strings.Contains(evs[0].Body, "5 more") {
		t.Errorf("body = %q; want it to name servers and count the rest", evs[0].Body)
	}
}

func (b *bypassRig) detector() *DNSBypassDetector {
	return &DNSBypassDetector{State: b.store, Emit: b.eng, Location: time.UTC,
		Enabled:    func(ctx context.Context) (bool, error) { return b.eng.RuleEnabled(ctx, string(TemplateDNSBypass)) },
		Sources:    func() (map[netip.Addr]bool, bool) { return map[netip.Addr]bool{adguardAddr: true}, true },
		IsExporter: func(a netip.Addr) bool { return a == routerAddr },
		Uses: func(context.Context, time.Time, time.Time) ([]flowdata.DNSUse, error) {
			return b.uses(b.clock.Now()), nil
		},
		Name: func(_ context.Context, m flow.MAC) DeviceRef { return DeviceRef{MAC: m.String(), Name: "Phone"} }}
}

func dnsUse(host netip.Addr, mac flow.MAC, server netip.Addr, last time.Time) flowdata.DNSUse {
	return flowdata.DNSUse{MAC: mac, Host: host, Server: server, Port: 53, Flows: 4, Last: last}
}

// told lists what each Event says, oldest first: whether it goes on, and the servers.
func told(evs []EventView) []string {
	var out []string
	for _, e := range evs {
		word := "new"
		if e.Ongoing {
			word = "ongoing"
		}
		out = append(out, word+" "+strings.Join(e.Servers, ","))
	}
	slices.Reverse(out)
	return out
}

func dns(n int) netip.Addr { return netip.AddrFrom4([4]byte{198, 51, byte(100 + n/256), byte(n)}) }

func TestAServerThatIsNewDuringABypassIsReportedAtOnce(t *testing.T) {
	b := newBypassRig(t)
	b.always(phoneAddr, phone, dns(1))
	b.step(t, time.Minute)
	b.step(t, 2*time.Hour) // past the cooldown
	b.always(phoneAddr, phone, dns(1), dns(2), dns(3))
	b.step(t, time.Minute)
	b.always(phoneAddr, phone, dns(1), dns(4))
	b.step(t, time.Minute)
	b.step(t, BatchWindow)
	evs := b.events(t)
	eq(t, told(evs), []string{"new 198.51.100.1", "new 198.51.100.2,198.51.100.3", "new 198.51.100.4"})
	eq(t, b.good.titles(), []string{"Phone bypasses AdGuard Home", "Phone bypasses AdGuard Home (2)"})
	if want := "Phone sent DNS to 2 servers instead of AdGuard Home (8 Flows): 198.51.100.2, 198.51.100.3."; evs[1].Body != want {
		t.Errorf("body = %q, want %q", evs[1].Body, want)
	}

	// The next day's Event names every server used since the last ones, and isn't sent.
	b.always(phoneAddr, phone, dns(1))
	b.step(t, 20*time.Hour)
	b.step(t, BatchWindow)
	evs = b.events(t)
	eq(t, told(evs)[3:], []string{"ongoing 198.51.100.1,198.51.100.4"})
	eq(t, states(evs[:1]), []string{"A:suppressedongoing"})
	if n := len(b.good.titles()); n != 2 {
		t.Errorf("messages = %q, want no more", b.good.titles())
	}
	if !strings.HasPrefix(evs[0].Body, "Phone still sends DNS to 2 servers instead of AdGuard Home, since ") {
		t.Errorf("body = %q", evs[0].Body)
	}
}

func TestSwitchingTheBypassRuleOffAndOnGivesNoSecondDailyEvent(t *testing.T) {
	b := newBypassRig(t)
	b.always(phoneAddr, phone, dns(1))
	b.step(t, time.Minute)
	b.step(t, 15*time.Hour)
	eq(t, told(b.events(t)), []string{"new 198.51.100.1", "ongoing 198.51.100.1"})
	for range 2 {
		b.setRule(t, false)
		b.step(t, time.Minute)
		b.setRule(t, true)
		b.step(t, time.Minute)
		b.step(t, time.Minute)
	}
	// Each time it is on again, it says what goes on.
	eq(t, told(b.events(t)), []string{"new 198.51.100.1", "ongoing 198.51.100.1", "new 198.51.100.1", "new 198.51.100.1"})
}

// failing is an Emitter or a state that stops working, as a crash at that point would.
type failing struct {
	StateStore
	Emitter
	emits, saves int // how many more succeed
}

var errCrash = errors.New("crashed")

func (f *failing) Emit(ctx context.Context, ev Event) error {
	if f.emits--; f.emits < 0 {
		return errCrash
	}
	return f.Emitter.Emit(ctx, ev)
}

func (f *failing) SetNotificationState(ctx context.Context, values map[string]string) error {
	if f.saves--; f.saves < 0 {
		return errCrash
	}
	return f.StateStore.SetNotificationState(ctx, values)
}

func TestACrashNeitherLosesNorRepeatsABypassEvent(t *testing.T) {
	for _, at := range []struct{ emits, saves int }{{0, 0}, {0, 1}, {1, 1}, {1, 2}} {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			b := newBypassRig(t)
			crash := func() {
				t.Helper()
				b.clock.Advance(time.Minute)
				f := &failing{StateStore: b.store, Emitter: b.eng, emits: at.emits, saves: at.saves}
				b.d.State, b.d.Emit = f, f
				if err := b.d.Check(context.Background(), b.clock.Now()); (err == nil) != (at.saves == 2) {
					t.Fatalf("the check gave %v", err)
				}
				b.d = b.detector()
			}
			b.always(phoneAddr, phone, dns(1))
			crash()
			// Another server is used by the time Flowmon runs again.
			b.always(phoneAddr, phone, dns(1), dns(2))
			b.step(t, time.Minute)
			b.step(t, time.Minute)
			var servers []string
			for _, e := range b.events(t) {
				servers = append(servers, e.Servers...)
			}
			slices.Sort(servers)
			eq(t, servers, []string{"198.51.100.1", "198.51.100.2"})

			b.clock.Advance(15 * time.Hour)
			crash()
			b.step(t, time.Minute)
			b.step(t, time.Minute)
			evs := b.events(t)
			if !evs[0].Ongoing || evs[1].Ongoing {
				t.Errorf("events = %q, want one more, for the day", told(evs))
			}
		})
	}
}

func TestAnUpgradeFrom280DoesNotSendKnownBypassesAgain(t *testing.T) {
	b := newBypassRig(t)
	ctx := context.Background()
	key := func(server netip.Addr) string { return "bypass:" + phone.String() + "|" + server.String() }
	if err := b.store.SetNotificationState(ctx, map[string]string{
		key(dns(1)): unixString(b.clock.Now().Add(-time.Hour)), key(dns(2)): unixString(b.clock.Now().Add(-30 * time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	b.always(phoneAddr, phone, dns(1))
	b.step(t, time.Minute)
	b.step(t, BatchWindow)
	eq(t, told(b.events(t)), []string{"ongoing 198.51.100.1"})
	eq(t, b.good.titles(), nil)
	state, err := b.store.NotificationState(ctx, "bypass:")
	if err != nil || len(state) != 1 {
		t.Errorf("state %v, %v; want one entry for the Device", state, err)
	}
	b.always(phoneAddr, phone, dns(2))
	b.step(t, time.Minute)
	eq(t, told(b.events(t)), []string{"ongoing 198.51.100.1", "new 198.51.100.2"})
}

func TestABypassStartsAgainAfterADayWithout(t *testing.T) {
	b := newBypassRig(t)
	b.always(phoneAddr, phone, dns(1))
	b.step(t, time.Minute)
	b.uses = func(time.Time) []flowdata.DNSUse { return nil }
	b.step(t, 23*time.Hour)
	eq(t, told(b.events(t)), []string{"new 198.51.100.1"})
	b.step(t, 2*time.Hour)
	if state, err := b.store.NotificationState(context.Background(), "bypass:"); err != nil || len(state) != 0 {
		t.Errorf("state %v, %v; want none after the bypass ended", state, err)
	}
	b.always(phoneAddr, phone, dns(1))
	b.step(t, time.Minute)
	eq(t, told(b.events(t)), []string{"new 198.51.100.1", "new 198.51.100.1"})
}

func TestOneDeviceIsOneBypassAndRelaysAreNone(t *testing.T) {
	b := newBypassRig(t)
	v6 := netip.MustParseAddr("2001:db8::44")
	nas := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 2}
	b.uses = func(now time.Time) []flowdata.DNSUse {
		tls := dnsUse(phoneAddr, phone, dns(1), now)
		tls.Port = 853
		return []flowdata.DNSUse{dnsUse(phoneAddr, phone, dns(1), now), tls, dnsUse(v6, phone, dns(1), now),
			dnsUse(adguardAddr, nas, dns(9), now), dnsUse(routerAddr, flow.MAC{}, dns(9), now),
			dnsUse(phoneAddr, phone, adguardAddr, now), dnsUse(phoneAddr, phone, routerAddr, now)}
	}
	b.step(t, time.Minute)
	evs := b.events(t)
	eq(t, told(evs), []string{"new 198.51.100.1"})
	if want := "Phone sent DNS to 198.51.100.1 instead of AdGuard Home (12 Flows)."; evs[0].Body != want {
		t.Errorf("body = %q, want %q", evs[0].Body, want)
	}
}

func TestAHostWithThousandsOfServersIsBounded(t *testing.T) {
	b := newBypassRig(t)
	n := 0
	b.uses = func(now time.Time) []flowdata.DNSUse { // 60 other servers at each check
		var out []flowdata.DNSUse
		for range 60 {
			n++
			out = append(out, dnsUse(phoneAddr, flow.MAC{}, dns(n), now))
		}
		return out
	}
	for range 20 {
		b.step(t, time.Minute)
	}
	evs := b.events(t)
	if len(evs) != 2 || len(evs[0].Servers) != 40 {
		t.Fatalf("events %q, want 60 servers and then the 40 up to the limit", told(evs))
	}
	b.step(t, 15*time.Hour)
	evs = b.events(t)
	if len(evs) != 3 || !evs[0].Ongoing || !strings.Contains(evs[0].Body, "more than 60 servers") {
		t.Errorf("%d events, the newest %q; want the next day's to say there were more", len(evs), evs[0].Body)
	}
	if l := evs[0].Link; l == nil || *l != (EventLink{"Local Host", "/hosts/192.168.88.44"}) {
		t.Errorf("link %+v, want the Local Host's page", l)
	}
	state, err := b.store.NotificationState(context.Background(), "bypass:")
	if err != nil || len(state["bypass:"+phoneAddr.String()]) > 20_000 {
		t.Errorf("state of %d bytes, %v", len(state["bypass:"+phoneAddr.String()]), err)
	}
}
