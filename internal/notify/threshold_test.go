package notify

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

const laptopMAC = "02:00:00:00:00:01"

var laptop = mustMAC(laptopMAC)

func mustMAC(s string) flow.MAC {
	m, err := flow.ParseMAC(s)
	if err != nil {
		panic(err)
	}
	return m
}

// usage is a download of bytes from a Remote IP in CN, finishing at end.
func usage(mac flow.MAC, host string, end time.Time, bytes uint64) flow.Flow {
	local, peer := netip.MustParseAddr(host), netip.MustParseAddr("198.51.100.7")
	return flow.Flow{Exporter: netip.MustParseAddr("192.0.2.1"), Received: end, ExportTime: end, Start: end, End: end,
		Src: peer, Dst: local, SrcPort: 443, DstPort: 50000, Protocol: 6, Bytes: bytes, Packets: 1,
		Direction: flow.DirectionInbound, Local: local, Peer: peer, LocalPort: 50000, PeerPort: 443, LocalMAC: mac,
		PeerCountry: "CN", PeerASN: 4134, Fields: []byte{0}}
}

func (r *rig) detector() *ThresholdDetector {
	return &ThresholdDetector{State: r.store, Emit: r.eng, Rules: r.store, Traffic: r.store,
		Name: func(_ context.Context, m flow.MAC) DeviceRef { return DeviceRef{MAC: m.String(), Name: "Laptop"} }}
}

func (r *rig) write(t *testing.T, fs ...flow.Flow) {
	t.Helper()
	if err := r.store.Write(context.Background(), fs); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) newRule(t *testing.T, template TemplateID, params map[string]string) RuleView {
	t.Helper()
	v, err := r.eng.CreateRule(context.Background(), RuleCreate{Template: template, Params: params, Recipients: r.channelIDs()})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

var laptopOver100MB = map[string]string{"subject": "device", "device": laptopMAC, "amount": "100", "unit": "MB", "window": "1", "window_unit": "hours"}

func TestThresholdFiresOnceUntilDroppedAndCooledDown(t *testing.T) {
	ctx := context.Background()
	s := newSink(t, 200)
	r := newRig(t, "", s)
	r.eng.name = func(_ context.Context, m flow.MAC) DeviceRef { return DeviceRef{MAC: m.String(), Name: "Laptop"} }
	rule := r.newRule(t, TemplateTrafficOver, laptopOver100MB)
	if rule.Sentence != "When Laptop downloads more than 100 MB in 1 hour." {
		t.Errorf("sentence %q", rule.Sentence)
	}
	d := r.detector()
	check := func() {
		t.Helper()
		if err := d.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	at := func(m int) time.Time { return time.Date(2026, 12, 7, 9, m, 0, 0, time.UTC) }

	// 150 MB at 09:10 is over 100 MB in an hour.
	r.write(t, usage(laptop, "192.0.2.10", at(10), 150e6))
	r.clock.Advance(15 * time.Minute) // 09:15
	check()
	if got := len(r.events(t)); got != 1 {
		t.Fatalf("%d events after the crossing, want 1", got)
	}
	ev := r.events(t)[0]
	if ev.Title != "Laptop downloaded 150 MB in 1 hour" || ev.Subject != laptopMAC {
		t.Errorf("event %q about %q", ev.Title, ev.Subject)
	}
	eq(t, states(r.events(t)), []string{"A:pending"})

	// Still over a few minutes later: nothing more.
	r.clock.Advance(10 * time.Minute)
	check()
	if got := len(r.events(t)); got != 1 {
		t.Errorf("%d events while still over, want 1", got)
	}

	// The first burst leaves the window at 10:10, and the cooldown from 09:15 ended at
	// 10:15. A burst at 10:20 is a new crossing and is sent.
	r.clock.Advance(50 * time.Minute) // 10:15
	check()
	r.write(t, usage(laptop, "192.0.2.10", at(80), 150e6)) // 10:20
	r.clock.Advance(10 * time.Minute)                      // 10:25
	check()
	evs := r.events(t)
	if len(evs) != 2 {
		t.Fatalf("%d events after the second burst, want 2", len(evs))
	}
	eq(t, states(evs), []string{"A:pending", "A:pending"})
}

func TestThresholdCrossingInsideCooldownIsRecordedAsHeld(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	rule := r.newRule(t, TemplateTrafficOver, laptopOver100MB)
	cooldown := 6 * 3600
	if _, err := r.eng.UpdateRule(ctx, rule.ID, RuleUpdate{CooldownSeconds: &cooldown}); err != nil {
		t.Fatal(err)
	}
	d := r.detector()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 7, h, m, 0, 0, time.UTC) }
	step := func(to time.Time) {
		t.Helper()
		r.clock.Advance(to.Sub(r.clock.Now()))
		if err := d.Check(ctx, to); err != nil {
			t.Fatal(err)
		}
	}
	r.write(t, usage(laptop, "192.0.2.10", at(9, 10), 150e6))
	step(at(9, 15))  // fires
	step(at(10, 30)) // the traffic left the window: under the limit, cooldown running
	r.write(t, usage(laptop, "192.0.2.10", at(10, 40), 150e6))
	step(at(10, 45)) // over again, held back
	eq(t, states(r.events(t)), []string{"A:pending", "A:suppressedcooldown"})

	// Still over once the cooldown ends: one note, then quiet.
	r.write(t, usage(laptop, "192.0.2.10", at(15, 10), 150e6))
	step(at(15, 14)) // under, cooldown not over yet... the burst at 10:40 left the window
	step(at(15, 20)) // over, and the cooldown from 09:15 ended at 15:15
	step(at(15, 30))
	step(at(15, 40))
	var notes int
	for _, e := range r.events(t) {
		for _, dl := range e.Deliveries {
			if dl.Reason == stillOverReason {
				notes++
			}
		}
	}
	if notes > 1 {
		t.Errorf("%d notes about still being over, want at most 1", notes)
	}
}

func TestThresholdRulesFilterByPeerAndSubject(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	cn := r.newRule(t, TemplateTrafficWith, map[string]string{"subject": "any_device", "amount": "100", "unit": "MB", "peer_kind": "country", "peer": "cn", "window": "1", "window_unit": "hours"})
	us := r.newRule(t, TemplateTrafficWith, map[string]string{"subject": "any_device", "amount": "100", "unit": "MB", "peer_kind": "country", "peer": "US", "window": "1", "window_unit": "hours"})
	other := r.newRule(t, TemplateTrafficOver, map[string]string{"subject": "device", "device": "02:00:00:00:00:99", "amount": "1", "unit": "MB", "window": "1", "window_unit": "hours"})
	host := r.newRule(t, TemplateTrafficOver, map[string]string{"subject": "host", "host": "192.0.2.10", "direction": "upload", "amount": "1", "unit": "MB"})
	net := r.newRule(t, TemplateTrafficOver, map[string]string{"subject": "network", "amount": "100", "unit": "MB"})
	if cn.Sentence != "When any Device downloads more than 100 MB from country CN in 1 hour." {
		t.Errorf("sentence %q", cn.Sentence)
	}
	end := time.Date(2026, 12, 7, 9, 10, 0, 0, time.UTC)
	r.write(t, usage(laptop, "192.0.2.10", end, 150e6), usage(mustMAC("02:00:00:00:00:02"), "192.0.2.11", end, 60e6))
	r.clock.Advance(15 * time.Minute)
	if err := r.detector().Check(ctx, r.clock.Now()); err != nil {
		t.Fatal(err)
	}
	fired := map[string][]string{}
	for _, e := range r.events(t) {
		fired[e.Rule] = append(fired[e.Rule], e.Subject)
	}
	if len(fired[cn.ID]) != 1 || fired[cn.ID][0] != laptopMAC {
		t.Errorf("the CN rule fired for %v, want just the laptop", fired[cn.ID])
	}
	if len(fired[us.ID])+len(fired[other.ID])+len(fired[host.ID]) != 0 {
		t.Errorf("rules that shouldn't fire did: %v", fired)
	}
	if len(fired[net.ID]) != 1 || fired[net.ID][0] != "network" {
		t.Errorf("network rule fired for %v (210 MB in all)", fired[net.ID])
	}
}

func TestThresholdSustainedRate(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	// 1 Mbit/s is 7.5 MB a minute.
	r.newRule(t, TemplateSustained, map[string]string{"subject": "device", "device": laptopMAC, "rate": "1", "rate_unit": "Mbit/s", "minutes": "3"})
	var fs []flow.Flow
	for m := 1; m <= 4; m++ { // 09:01 .. 09:04, 10 MB each, but a gap at 09:03
		if m != 3 {
			fs = append(fs, usage(laptop, "192.0.2.10", time.Date(2026, 12, 7, 9, m, 0, 0, time.UTC), 10e6))
		}
	}
	r.write(t, fs...)
	r.clock.Advance(5 * time.Minute)
	d := r.detector()
	if err := d.Check(ctx, r.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if got := len(r.events(t)); got != 0 {
		t.Fatalf("fired with a gap in the minutes: %d events", got)
	}
	r.write(t, usage(laptop, "192.0.2.10", time.Date(2026, 12, 7, 9, 3, 30, 0, time.UTC), 10e6), usage(laptop, "192.0.2.10", time.Date(2026, 12, 7, 9, 5, 0, 0, time.UTC), 10e6))
	r.clock.Advance(time.Minute) // 09:06: minutes 09:03 to 09:05 are all above the rate
	if err := d.Check(ctx, r.clock.Now()); err != nil {
		t.Fatal(err)
	}
	evs := r.events(t)
	if len(evs) != 1 || !strings.Contains(evs[0].Title, "kept downloading above 1 Mbit/s for 3 minutes") {
		t.Fatalf("events %+v", evs)
	}
}

func TestThresholdWatermarkHoldsBackRecentMinutes(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	r.newRule(t, TemplateTrafficOver, laptopOver100MB)
	r.write(t, usage(laptop, "192.0.2.10", time.Date(2026, 12, 7, 9, 10, 0, 0, time.UTC), 150e6))
	d := r.detector()
	d.Watermark = func() time.Duration { return 10 * time.Minute }
	r.clock.Advance(15 * time.Minute) // 09:15: the minutes up to 09:05 are final
	if err := d.Check(ctx, r.clock.Now()); err != nil || len(r.events(t)) != 0 {
		t.Fatalf("evaluated minutes behind the watermark: %v, %d events", err, len(r.events(t)))
	}
	r.clock.Advance(10 * time.Minute)
	if err := d.Check(ctx, r.clock.Now()); err != nil || len(r.events(t)) != 1 {
		t.Fatalf("%v, %d events", err, len(r.events(t)))
	}
}

func TestCreateEditDeleteRules(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	rule := r.newRule(t, TemplateTrafficOver, laptopOver100MB)
	if rule.Builtin || !rule.Enabled || rule.LastFired != nil || rule.Values["device"] != laptopMAC {
		t.Errorf("rule %+v", rule)
	}

	big := map[string]string{"subject": "network", "amount": "1.5", "unit": "TB", "window": "6", "window_unit": "hours"}
	edited, err := r.eng.UpdateRule(ctx, rule.ID, RuleUpdate{Params: &big})
	if err != nil || edited.Sentence != "When the whole network downloads more than 1.5 TB in 6 hours." {
		t.Fatalf("%v %+v", err, edited)
	}
	if _, err := r.eng.UpdateRule(ctx, "new_device", RuleUpdate{Params: &big}); err == nil {
		t.Error("changed the parameters of a built-in Rule")
	}

	if err := r.eng.DeleteRule(ctx, "new_device"); err == nil || errors.Is(err, ErrNoRule) {
		t.Errorf("deleting a built-in Rule: %v", err)
	}
	if err := r.eng.DeleteRule(ctx, rule.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.eng.DeleteRule(ctx, rule.ID); !errors.Is(err, ErrNoRule) {
		t.Errorf("deleting twice: %v", err)
	}
	views, _ := r.eng.Rules(ctx)
	for _, v := range views {
		if v.ID == rule.ID {
			t.Error("the deleted Rule is still listed")
		}
	}
}

func TestThresholdParamsAreChecked(t *testing.T) {
	cases := []struct {
		name     string
		template TemplateID
		params   map[string]string
		field    string
	}{
		{"no amount", TemplateTrafficOver, map[string]string{"subject": "network"}, "amount"},
		{"zero amount", TemplateTrafficOver, map[string]string{"subject": "network", "amount": "0"}, "amount"},
		{"device needs a MAC", TemplateTrafficOver, map[string]string{"subject": "device", "amount": "1"}, "device"},
		{"bad MAC", TemplateTrafficOver, map[string]string{"subject": "device", "device": "laptop", "amount": "1"}, "device"},
		{"bad host", TemplateTrafficOver, map[string]string{"subject": "host", "host": "laptop", "amount": "1"}, "host"},
		{"window too long", TemplateTrafficOver, map[string]string{"subject": "network", "amount": "1", "window": "25", "window_unit": "hours"}, "window"},
		{"window zero", TemplateTrafficOver, map[string]string{"subject": "network", "amount": "1", "window": "0"}, "window"},
		{"unknown unit", TemplateTrafficOver, map[string]string{"subject": "network", "amount": "1", "unit": "PB"}, "unit"},
		{"unknown setting", TemplateTrafficOver, map[string]string{"subject": "network", "amount": "1", "color": "red"}, "color"},
		{"bad country", TemplateTrafficWith, map[string]string{"subject": "network", "amount": "1", "peer": "China"}, "peer"},
		{"bad asn", TemplateTrafficWith, map[string]string{"subject": "network", "amount": "1", "peer_kind": "asn", "peer": "google"}, "peer"},
		{"rate minutes", TemplateSustained, map[string]string{"subject": "network", "rate": "5", "minutes": "2000"}, "minutes"},
		{"built-in", TemplateNewDevice, map[string]string{}, "template"},
	}
	for _, c := range cases {
		_, _, err := parseThreshold(c.template, c.params)
		var inv *InvalidError
		if !errors.As(err, &inv) || inv.Field != c.field {
			t.Errorf("%s: %v, want a problem with %q", c.name, err, c.field)
		}
	}
	// A hidden field's stale value is dropped, not an error.
	_, prepared, err := parseThreshold(TemplateTrafficOver, map[string]string{"subject": "network", "amount": "2", "device": "x", "host": "y"})
	if err != nil || prepared["device"] != "" || prepared["host"] != "" || prepared["window"] != "1" {
		t.Errorf("%v %v", err, prepared)
	}
}

func TestThresholdMessagesRender(t *testing.T) {
	title, body, err := thresholdKind.Message.render(thresholdKind.Sample)
	if err != nil || !strings.Contains(title, "Laptop") || !strings.Contains(body, "The limit is 2 GB") {
		t.Errorf("%q %q %v", title, body, err)
	}
}

func TestStepThreshold(t *testing.T) {
	at := func(m int) time.Time {
		return time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC).Add(time.Duration(m) * time.Minute)
	}
	hour := time.Hour
	type in struct {
		minute int
		over   bool
		want   thresholdAction
	}
	steps := []in{
		{0, false, actNone},
		{1, true, actFire},
		{2, true, actNone},
		{3, false, actNone},
		{10, true, actRepeat}, // dropped under, back over inside the hour
		{30, true, actNone},   // still over
		{61, true, actStill},  // the hour is over, but it never dropped
		{62, true, actNone},   // told once
		{70, false, actNone},  // dropped, cooldown over: ready again
		{80, true, actFire},   // a new crossing
	}
	var st thresholdState
	for _, s := range steps {
		var act thresholdAction
		if st, act = stepThreshold(st, at(s.minute), s.over, hour); act != s.want {
			t.Errorf("minute %d over=%v: action %d, want %d", s.minute, s.over, act, s.want)
		}
	}
	// State survives its text form.
	if got := parseThresholdState(st.String()); got != st {
		t.Errorf("%+v became %+v", st, got)
	}
	// With no cooldown every crossing fires and nothing is noted.
	st = thresholdState{}
	for i, want := range []thresholdAction{actFire, actNone, actNone, actNone, actFire} {
		over := i != 3
		var act thresholdAction
		if st, act = stepThreshold(st, at(i), over, 0); act != want && !(i == 2 && act == actNone) {
			t.Errorf("no cooldown, step %d: action %d, want %d", i, act, want)
		}
	}
}

func TestPreviewCountsWhatTheRuleWouldHaveDone(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	r.eng.traffic = r.store
	r.eng.name = func(_ context.Context, m flow.MAC) DeviceRef { return DeviceRef{MAC: m.String(), Name: "Laptop"} }
	now := r.clock.Now()
	// Three bursts a day apart; the first two are far enough apart for the cooldown.
	r.write(t, usage(laptop, "192.0.2.10", now.Add(-5*24*time.Hour), 150e6), usage(laptop, "192.0.2.10", now.Add(-3*24*time.Hour), 150e6),
		usage(laptop, "192.0.2.10", now.Add(-3*24*time.Hour+10*time.Minute), 150e6))
	p, err := r.eng.PreviewRule(ctx, PreviewInput{Template: TemplateTrafficOver, Params: laptopOver100MB})
	if err != nil {
		t.Fatal(err)
	}
	if p.Sent != 2 || p.Held != 0 || len(p.Fires) != 2 || p.Fires[0].Subject != "Laptop" || p.DataSince == nil {
		t.Errorf("preview %+v", p)
	}
	none := 0
	p, _ = r.eng.PreviewRule(ctx, PreviewInput{Template: TemplateTrafficOver, Params: laptopOver100MB, CooldownSeconds: &none})
	if p.Sent != 2 {
		t.Errorf("no cooldown: %+v", p)
	}
	week := 7 * 24 * 3600
	big := map[string]string{"subject": "network", "amount": "1", "unit": "TB"}
	p, _ = r.eng.PreviewRule(ctx, PreviewInput{Template: TemplateTrafficOver, Params: big, CooldownSeconds: &week})
	if p.Sent != 0 || len(p.Fires) != 0 {
		t.Errorf("1 TB: %+v", p)
	}
}

// BenchmarkThresholdCheck times one evaluation of 50 Rules over a day of traffic from
// 60 Devices. Run it with: go test ./internal/notify -run xxx -bench ThresholdCheck
func BenchmarkThresholdCheck(b *testing.B) {
	t := &testing.T{}
	ctx := context.Background()
	r := newRig(t, b.TempDir(), newSink(t, 200))
	day := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	var fs []flow.Flow
	for dev := 1; dev <= 60; dev++ {
		mac := mustMAC(fmt.Sprintf("02:00:00:00:01:%02x", dev))
		host := fmt.Sprintf("192.0.2.%d", dev)
		for m := 0; m < 24*60; m += 2 {
			fs = append(fs, usage(mac, host, day.Add(time.Duration(m)*time.Minute), 1e5))
		}
		if len(fs) > 20000 {
			r.write(t, fs...)
			fs = nil
		}
	}
	r.write(t, fs...)
	for i := range 50 {
		subject := []string{"any_device", "network", "host"}[i%3]
		p := map[string]string{"subject": subject, "amount": fmt.Sprint(1000 + i), "unit": "GB", "window": "1", "window_unit": "hours"}
		if subject == "host" {
			p["host"] = "192.0.2.5"
		}
		tpl := TemplateTrafficOver
		if i%5 == 0 {
			tpl, p["peer_kind"], p["peer"] = TemplateTrafficWith, "country", "CN"
		}
		r.newRule(t, tpl, p)
	}
	d := r.detector()
	now := day.Add(24 * time.Hour)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d.lastEnd = time.Time{}
		if err := d.Check(ctx, now.Add(time.Duration(i)*time.Minute)); err != nil {
			b.Fatal(err)
		}
	}
}
