package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog/ownlogtest"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// sink is a webhook receiver that keeps what it was sent.
type sink struct {
	srv    *httptest.Server
	mu     sync.Mutex
	status int
	got    []sunk
}

type sunk struct {
	Title string          `json:"title"`
	Body  string          `json:"body"`
	Link  string          `json:"link"`
	Event json.RawMessage `json:"event"`
}

func newSink(t *testing.T, status int) *sink {
	t.Helper()
	s := &sink{status: status}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.status/100 == 2 {
			var m sunk
			_ = json.Unmarshal(b, &m)
			s.got = append(s.got, m)
		}
		w.WriteHeader(s.status)
		if s.status/100 != 2 {
			_, _ = w.Write([]byte("sink says no"))
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *sink) titles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, m := range s.got {
		out = append(out, m.Title)
	}
	return out
}

// rig is an Engine on a real Flow Store with webhook Channels.
type rig struct {
	*env
	eng   *Engine
	clock *clock
}

func newRig(t *testing.T, dir string, sinks ...*sink) *rig {
	t.Helper()
	ctx := context.Background()
	r := &rig{env: newEnv(t, dir), clock: &clock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)}}
	if len(r.m.List()) == 0 {
		for i, s := range sinks {
			if _, err := r.m.Create(ctx, Input{Kind: "webhook", Name: string(rune('A' + i)), Enabled: true, Settings: map[string]string{"url": s.srv.URL}, Secrets: map[string]string{"signingSecret": ownlogtest.Secret}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.eng = NewEngine(EngineOptions{Store: r.store, Channels: r.m, Now: r.clock.Now, Logger: ownlogtest.Logger(t), PublicURL: func() string { return "https://flowmon.example" }})
	if err := r.eng.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) channelIDs() []string {
	var ids []string
	for _, c := range r.m.List() {
		ids = append(ids, c.ID)
	}
	return ids
}

func (r *rig) events(t *testing.T) []EventView {
	t.Helper()
	page, err := r.eng.Events(context.Background(), EventQuery{Limit: 100}, LinkAccess{})
	if err != nil {
		t.Fatal(err)
	}
	return page.Events
}

// states lists each Event's delivery states, oldest Event first, by Channel name.
func states(evs []EventView) []string {
	var out []string
	for i := len(evs) - 1; i >= 0; i-- {
		for _, d := range evs[i].Deliveries {
			out = append(out, d.ChannelName+":"+d.State+d.Reason)
		}
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
}

type memState struct{ m map[string]string }

func (s *memState) NotificationState(_ context.Context, prefix string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range s.m {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out, nil
}

func (s *memState) NotificationEventExists(context.Context, string) (bool, error) { return true, nil }

func (s *memState) SetNotificationState(_ context.Context, values map[string]string) error {
	for k, v := range values {
		if v == "" {
			delete(s.m, k)
		} else {
			s.m[k] = v
		}
	}
	return nil
}

// Every built-in kind renders its message from its own sample, so a typo in a message
// template fails here rather than when the Event happens.
func TestBuiltinMessagesRender(t *testing.T) {
	for _, tpl := range templates {
		for _, k := range tpl.Kinds {
			title, body, err := k.Message.render(k.Sample)
			if err != nil || title == "" || body == "" {
				t.Errorf("%s/%s: %q %q %v", tpl.ID, k.Kind, title, body, err)
			}
		}
	}
	if got := (DeviceRef{MAC: "aa:bb:cc:dd:ee:ff", Vendor: "Acme"}).Label(); got != "Acme aa:bb:cc:dd:ee:ff" {
		t.Errorf("unnamed Device = %q", got)
	}
	if got := (DeviceRef{MAC: "aa:bb:cc:dd:ee:ff", Vendor: "Acme", Name: "Kitchen tablet"}).Label(); got != "Kitchen tablet" {
		t.Errorf("named Device = %q", got)
	}
}

func TestBuiltinRulesSeededWithoutChannelsSendToTheFirstOne(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "")
	r.m.OnCreate(r.eng.ChannelAdded)
	add := func(name string) string {
		t.Helper()
		st, err := r.m.Create(ctx, Input{Kind: "webhook", Name: name, Enabled: true, Settings: map[string]string{"url": "http://192.0.2.1/"}})
		if err != nil {
			t.Fatal(err)
		}
		return st.ID
	}
	recipients := func() map[string][]string {
		t.Helper()
		rules, err := r.eng.Rules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]string{}
		for _, v := range rules {
			out[v.ID] = v.Recipients
		}
		return out
	}
	// The user turns flows_stopped off before adding a Channel: it's theirs now.
	r.clock.Advance(time.Minute)
	off := false
	if _, err := r.eng.UpdateRule(ctx, "flows_stopped", RuleUpdate{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	first := add("First")
	add("Second")
	for id, got := range recipients() {
		want := 1
		if id == "flows_stopped" {
			want = 0
		}
		if len(got) != want || (want == 1 && got[0] != first) {
			t.Errorf("%s sends to %v", id, got)
		}
	}
	// Deleting the only Recipient leaves an untouched Rule with nobody; the next Channel
	// takes its place.
	if err := r.m.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}
	third := add("Third")
	if got := recipients()["new_device"]; len(got) != 1 || got[0] != third {
		t.Errorf("new_device after the delete sends to %v", got)
	}
}

func TestSeedCreatesBuiltinRulesOnceForTheChannelsThatExist(t *testing.T) {
	ctx := context.Background()
	a := newSink(t, 200)
	r := newRig(t, "", a)
	rules, err := r.eng.Rules(ctx)
	builtin := 0
	for _, tpl := range templates {
		if tpl.Builtin {
			builtin++
		}
	}
	if err != nil || len(rules) != builtin {
		t.Fatalf("rules = %v, %v", rules, err)
	}
	for _, v := range rules {
		tpl, _ := templateByID(v.Template)
		if !v.Builtin || v.Enabled != tpl.Enabled || len(v.Recipients) != 1 || v.CooldownSeconds != 3600 {
			t.Errorf("rule %s = %+v", v.ID, v)
		}
	}
	// The user switches one off and picks no Recipients; a Channel added later isn't
	// added; seeding again changes nothing.
	off := false
	none := []string{}
	if _, err := r.eng.UpdateRule(ctx, "new_device", RuleUpdate{Enabled: &off, Recipients: &none}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Create(ctx, Input{Kind: "webhook", Name: "Later", Enabled: true, Settings: map[string]string{"url": a.srv.URL}}); err != nil {
		t.Fatal(err)
	}
	if err := r.eng.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	rules, _ = r.eng.Rules(ctx)
	for _, v := range rules {
		switch v.ID {
		case "new_device":
			if v.Enabled || len(v.Recipients) != 0 {
				t.Errorf("new_device = %+v", v)
			}
		default:
			if len(v.Recipients) != 1 {
				t.Errorf("%s = %+v", v.ID, v)
			}
		}
	}
	if _, err := r.eng.UpdateRule(ctx, "new_device", RuleUpdate{Recipients: &[]string{"nope"}}); err == nil {
		t.Error("a Recipient that isn't a Channel was accepted")
	}
}

func TestFlowsStoppedThenResumedSendsOneMessageEach(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	started := r.clock.Now()
	st := collector.Status{Started: started, Exporters: []collector.ExporterStatus{{Address: "192.0.2.1", Approval: "approved"}}}
	d := &FlowsDetector{State: r.store, Emit: r.eng, Status: func() collector.Status { return st }, WarnAfter: 10 * time.Minute}
	step := func(by time.Duration) {
		t.Helper()
		r.clock.Advance(by)
		if err := d.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}

	// Flows arrive, then stop. Many checks while they are quiet send one message.
	// Flows have sub-second times; the saved state is in whole seconds.
	last := started.Add(time.Minute + 700*time.Millisecond)
	st.LastAccepted, st.LastAcceptedFrom = &last, "192.0.2.1"
	step(2 * time.Minute)
	for i := 0; i < 5; i++ {
		step(5 * time.Minute)
	}
	eq(t, good.titles(), []string{"Flows stopped arriving"})

	// Flowmon restarts while they are still quiet: the detector is new, the state is stored.
	d = &FlowsDetector{State: r.store, Emit: r.eng, Status: func() collector.Status { return st }, WarnAfter: 10 * time.Minute}
	step(time.Minute)
	eq(t, good.titles(), []string{"Flows stopped arriving"})

	// They come back; more checks add nothing.
	back := r.clock.Now()
	st.LastAccepted = &back
	step(30 * time.Second)
	step(time.Minute)
	eq(t, good.titles(), []string{"Flows stopped arriving", "Flows are arriving again"})
	if body := good.got[0].Body; !strings.Contains(body, "192.0.2.1") {
		t.Errorf("stopped body = %q", body)
	}
	if good.got[0].Link != "https://flowmon.example/sources/exporters/192.0.2.1" {
		t.Errorf("link = %q", good.got[0].Link)
	}
}

type fakeDevices struct {
	spans   []flowstore.MACSpan
	merges  []flowstore.DeviceMerge
	routers []flowstore.RouterMAC
}

func (f *fakeDevices) MACSpans(context.Context) ([]flowstore.MACSpan, error) { return f.spans, nil }
func (f *fakeDevices) DeviceMerges(context.Context) ([]flowstore.DeviceMerge, error) {
	return f.merges, nil
}
func (f *fakeDevices) RouterMACs(context.Context) ([]flowstore.RouterMAC, error) {
	return f.routers, nil
}

func TestNewDeviceSendsOneMessageNamingItAndAMergedPrivateAddressSendsNone(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	known := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	fresh := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 2}
	privateMerged := flow.MAC{0x02, 0, 0, 0, 0, 3}
	privateNew := flow.MAC{0x06, 0, 0, 0, 0, 4}
	dev := &fakeDevices{spans: []flowstore.MACSpan{{MAC: known, FirstSeen: r.clock.Now().Add(-48 * time.Hour)}}}
	names := map[flow.MAC]DeviceRef{known: {MAC: known.String(), Vendor: "Acme"}, fresh: {MAC: fresh.String(), Name: "Kitchen tablet"},
		privateMerged: {MAC: privateMerged.String()}, privateNew: {MAC: privateNew.String(), Vendor: ""}}
	d := &DevicesDetector{State: r.store, Emit: r.eng, Devices: dev, Name: func(_ context.Context, m flow.MAC) DeviceRef { return names[m] }}
	check := func(by time.Duration) {
		t.Helper()
		r.clock.Advance(by)
		if err := d.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}

	// The Devices that exist when Flowmon first looks aren't announced.
	check(0)
	eq(t, good.titles(), []string{})

	// A Device appears.
	now := r.clock.Now()
	dev.spans = append(dev.spans, flowstore.MACSpan{MAC: fresh, FirstSeen: now, Latest: netip.MustParseAddr("192.168.88.23")})
	check(time.Minute)
	check(time.Minute)
	eq(t, good.titles(), []string{"New Device: Kitchen tablet"})
	if !strings.Contains(good.got[0].Body, "192.168.88.23") || good.got[0].Link != "https://flowmon.example/devices/"+fresh.String() {
		t.Errorf("message = %+v", good.got[0])
	}

	// A Private Address shows up and is merged into a known Device before its grace ends,
	// and another one is not merged.
	now = r.clock.Now()
	dev.spans = append(dev.spans, flowstore.MACSpan{MAC: privateMerged, FirstSeen: now}, flowstore.MACSpan{MAC: privateNew, FirstSeen: now})
	check(time.Minute)
	eq(t, good.titles(), []string{"New Device: Kitchen tablet"})
	dev.merges = []flowstore.DeviceMerge{{MAC: privateMerged, Into: known, Reason: "auto"}}
	check(15 * time.Minute)
	check(time.Minute)
	eq(t, good.titles(), []string{"New Device: Kitchen tablet", "New Device: " + privateNew.String()})
}

func TestOneChannelFailingDoesNotHoldBackTheOther(t *testing.T) {
	ctx := context.Background()
	good, bad := newSink(t, 200), newSink(t, 500)
	r := newRig(t, "", good, bad)
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateSourceUnhealthy), Kind: KindSourceUnhealthy, Subject: "s1",
		Data: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Error: "refused"}}); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{`AdGuard Home source "Home" is failing`})
	eq(t, states(r.events(t)), []string{"A:sent", "B:pending"})

	// Retries after 1, 5 and 30 minutes; the fourth failure is the last.
	for _, wait := range []time.Duration{30 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute} {
		r.clock.Advance(wait)
		r.eng.Deliver(ctx)
	}
	evs := r.events(t)
	eq(t, states(evs), []string{"A:sent", "B:failed"})
	var failed DeliveryView
	for _, d := range evs[0].Deliveries {
		if d.State == "failed" {
			failed = d
		}
	}
	if failed.Attempts != 4 || !strings.Contains(failed.Error, "500") || !strings.Contains(failed.Error, "sink says no") {
		t.Errorf("failed delivery = %+v", failed)
	}
	eq(t, good.titles(), []string{`AdGuard Home source "Home" is failing`})

	// A failed delivery is not tried again.
	r.clock.Advance(24 * time.Hour)
	r.eng.Deliver(ctx)
	eq(t, states(r.events(t)), []string{"A:sent", "B:failed"})
}

func TestRestartLosesNothingAndSendsNothingTwice(t *testing.T) {
	ctx := context.Background()
	good, flaky := newSink(t, 200), newSink(t, 503)
	dir := t.TempDir()
	r := newRig(t, dir, good, flaky)
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateFlowsStopped), Kind: KindFlowsStopped, Subject: CollectionSubject,
		Data: FlowsStoppedData{Quiet: "10 minutes"}}); err != nil {
		t.Fatal(err)
	}
	// Flowmon stops before it sends anything.
	r.store.Close()

	r2 := newRig(t, dir)
	r2.clock.t = r.clock.Now().Add(time.Second)
	r2.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"Flows stopped arriving"})
	eq(t, states(r2.events(t)), []string{"A:sent", "B:pending"})

	// It stops again with the flaky Channel's send still pending, which then recovers.
	r2.store.Close()
	flaky.mu.Lock()
	flaky.status = 200
	flaky.mu.Unlock()
	r3 := newRig(t, dir)
	r3.clock.t = r.clock.Now().Add(2 * time.Minute)
	r3.eng.Deliver(ctx)
	r3.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"Flows stopped arriving"})
	eq(t, flaky.titles(), []string{"Flows stopped arriving"})
	eq(t, states(r3.events(t)), []string{"A:sent", "B:sent"})
}

func TestCooldownSuppressesRepeatsButNotAnAlertAfterARecovery(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	down := func() {
		t.Helper()
		if err := r.eng.Emit(ctx, Event{Rule: string(TemplateSourceUnhealthy), Kind: KindSourceUnhealthy, Subject: "s1", Data: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Error: "x"}}); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}
	up := func() {
		t.Helper()
		if err := r.eng.Emit(ctx, Event{Rule: string(TemplateSourceUnhealthy), Kind: KindSourceRecovered, Subject: "s1", Data: SourceData{Name: "Home", Kind: "AdGuard Home", KindID: "adguard", Down: "1 minute"}}); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}
	other := func() {
		t.Helper()
		if err := r.eng.Emit(ctx, Event{Rule: string(TemplateSourceUnhealthy), Kind: KindSourceUnhealthy, Subject: "s2", Data: SourceData{Name: "Other", Kind: "SNMP", KindID: "snmp", Error: "x"}}); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}
	down()
	r.clock.Advance(10 * time.Minute)
	down()  // within the hour: recorded, not sent
	other() // another subject has its own cooldown
	r.clock.Advance(51 * time.Minute)
	down() // the hour has passed
	eq(t, states(r.events(t)), []string{"A:sent", "A:suppressedcooldown", "A:sent", "A:sent"})

	r.clock.Advance(time.Minute)
	down() // cooling again
	up()   // a recovery is always sent
	down() // and an alert after it is a new problem
	eq(t, states(r.events(t))[4:], []string{"A:suppressedcooldown", "A:sent", "A:sent"})
	if n := len(good.titles()); n != 5 {
		t.Errorf("sent %d messages: %q", n, good.titles())
	}

	// A cooldown of 0 holds nothing back.
	zero := 0
	if _, err := r.eng.UpdateRule(ctx, string(TemplateSourceUnhealthy), RuleUpdate{CooldownSeconds: &zero}); err != nil {
		t.Fatal(err)
	}
	before := len(good.titles())
	down()
	down()
	if n := len(good.titles()) - before; n != 2 {
		t.Errorf("with no cooldown %d messages went out, want 2", n)
	}
}

func TestEventsOfOneRuleAndSubjectInTheWindowGoOutAsOneMessage(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	bypass := func(server string) {
		t.Helper()
		if err := r.eng.Emit(ctx, Event{Rule: string(TemplateDNSBypass), Kind: KindDNSBypass, Subject: "aa:bb:cc:00:00:01",
			Data: DNSBypassData{Device: DeviceRef{MAC: "aa:bb:cc:00:00:01", Name: "Phone"}, Server: server, Protocol: "DNS", Flows: 2}}); err != nil {
			t.Fatal(err)
		}
	}
	bypass("198.51.100.1")
	r.clock.Advance(3 * time.Minute)
	bypass("198.51.100.2")
	r.clock.Advance(3 * time.Minute)
	bypass("198.51.100.3")
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{}) // still held
	r.clock.Advance(4 * time.Minute)
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"Phone bypasses AdGuard Home (3)"})
	for _, s := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		if !strings.Contains(good.got[0].Body, s) {
			t.Errorf("body lacks %s: %q", s, good.got[0].Body)
		}
	}
	var ev struct{ Batch []json.RawMessage }
	if err := json.Unmarshal(good.got[0].Event, &ev); err != nil || len(ev.Batch) != 3 {
		t.Errorf("event = %s, %v", good.got[0].Event, err)
	}
	eq(t, states(r.events(t)), []string{"A:sent", "A:sent", "A:sent"})

	// The next one is inside the cooldown of the batch's first.
	r.clock.Advance(5 * time.Minute)
	bypass("198.51.100.4")
	r.clock.Advance(time.Hour)
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"Phone bypasses AdGuard Home (3)"})
	evs := states(r.events(t))
	eq(t, evs[len(evs)-1:], []string{"A:suppressedcooldown"})
}

func TestMutedSubjectIsRecordedAndNotSent(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	mac := "aa:bb:cc:00:00:01"
	emit := func() {
		t.Helper()
		if err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: mac, Data: NewDeviceData{Device: DeviceRef{MAC: mac}, Seen: "now"}}); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}
	if _, err := r.eng.Mute(ctx, mac, "bogus", "me"); err == nil {
		t.Error("a mute of a made-up length was accepted")
	}
	if _, err := r.eng.Mute(ctx, mac, MuteHour, "me"); err != nil {
		t.Fatal(err)
	}
	emit()
	eq(t, good.titles(), []string{})
	eq(t, states(r.events(t)), []string{"A:suppressedmuted"})

	// Another Device isn't muted.
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: "other", Data: NewDeviceData{Device: DeviceRef{MAC: "other"}, Seen: "now"}}); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	eq(t, good.titles(), []string{"New Device: other"})

	// The mute ends after an hour.
	r.clock.Advance(61 * time.Minute)
	if ms, _ := r.eng.Mutes(ctx); len(ms) != 0 {
		t.Errorf("mutes = %v", ms)
	}
	emit()
	eq(t, good.titles(), []string{"New Device: other", "New Device: " + mac})

	// Muting until it is lifted, and lifting it.
	if _, err := r.eng.Mute(ctx, mac, MuteForever, "me"); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(1000 * time.Hour)
	emit()
	if n := len(good.titles()); n != 2 {
		t.Errorf("a mute with no end let %d messages through, want 2", n)
	}
	if err := r.eng.Unmute(ctx, mac); err != nil {
		t.Fatal(err)
	}
	emit()
	if n := len(good.titles()); n != 3 {
		t.Errorf("after unmuting %d messages went out, want 3", n)
	}
}

func TestSourceUnhealthyAndRecoveredAreTransitionsNotStates(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	src := datasource.Status{Source: datasource.Source{ID: "s1", Kind: "adguard", Name: "Home", Enabled: true}}
	d := &SourcesDetector{State: r.store, Emit: r.eng, Sources: func() []datasource.Status { return []datasource.Status{src} },
		KindTitle: func(string) string { return "AdGuard Home" }, After: 2 * time.Minute}
	check := func(by time.Duration) {
		t.Helper()
		r.clock.Advance(by)
		if err := d.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}
	src.Health = datasource.Health{State: datasource.StateOK, Since: r.clock.Now()}
	check(0)
	// One failed poll is not enough; a Source that keeps failing is reported once.
	src.Health = datasource.Health{State: datasource.StateFailing, Since: r.clock.Now(), Error: "connection refused"}
	check(time.Minute)
	eq(t, good.titles(), []string{})
	for i := 0; i < 4; i++ {
		check(time.Minute)
	}
	eq(t, good.titles(), []string{`AdGuard Home source "Home" is failing`})
	if !strings.Contains(good.got[0].Body, "connection refused") {
		t.Errorf("body = %q", good.got[0].Body)
	}
	src.Health = datasource.Health{State: datasource.StateOK, Since: r.clock.Now()}
	check(time.Minute)
	check(time.Minute)
	eq(t, good.titles(), []string{`AdGuard Home source "Home" is failing`, `AdGuard Home source "Home" is healthy again`})

	// One that fails and is then switched off is forgotten without a "recovered".
	src.Health = datasource.Health{State: datasource.StateFailing, Since: r.clock.Now(), Error: "x"}
	r.clock.Advance(3 * time.Hour)
	check(0)
	src.Enabled, src.Health = false, datasource.Health{State: datasource.StateDisabled, Since: r.clock.Now()}
	check(time.Minute)
	src.Enabled, src.Health = true, datasource.Health{State: datasource.StateOK, Since: r.clock.Now()}
	check(time.Minute)
	if n := len(good.titles()); n != 3 {
		t.Errorf("messages = %q", good.titles())
	}
}

func TestDNSBypassIsReportedForOtherServersOnceUntilTheyStopForADay(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	mac := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	adguard, router, other := netip.MustParseAddr("192.168.88.2"), netip.MustParseAddr("192.168.88.1"), netip.MustParseAddr("8.8.8.8")
	var uses []flowdata.DNSUse
	meant, settled := map[netip.Addr]bool{adguard: true}, true
	d := &DNSBypassDetector{State: r.store, Emit: r.eng, Enabled: func(context.Context) (bool, error) { return true, nil }, Sources: func() (map[netip.Addr]bool, bool) { return meant, settled },
		IsExporter: func(a netip.Addr) bool { return a == router },
		Uses:       func(context.Context, time.Time, time.Time) ([]flowdata.DNSUse, error) { return uses, nil },
		Name:       func(_ context.Context, m flow.MAC) DeviceRef { return DeviceRef{MAC: m.String(), Name: "Phone"} }}
	check := func(by time.Duration) {
		t.Helper()
		r.clock.Advance(by)
		if err := d.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
		r.clock.Advance(BatchWindow)
		r.eng.Deliver(ctx)
	}
	use := func(server netip.Addr) flowdata.DNSUse {
		return flowdata.DNSUse{MAC: mac, Server: server, Port: 53, Flows: 4, Last: r.clock.Now()}
	}
	uses = []flowdata.DNSUse{use(adguard), use(router)}
	check(0)
	eq(t, good.titles(), []string{})
	uses = []flowdata.DNSUse{use(adguard), use(other)}
	// While a source's address is unknown, the other server may be that source.
	settled = false
	check(time.Minute)
	eq(t, good.titles(), []string{})
	settled = true
	check(time.Minute)
	check(5 * time.Minute)
	eq(t, good.titles(), []string{"Phone bypasses AdGuard Home"})
	if !strings.Contains(good.got[0].Body, "8.8.8.8") {
		t.Errorf("body = %q", good.got[0].Body)
	}
	// Still in use an hour later: not reported again. Gone for a day, then back: reported.
	uses = []flowdata.DNSUse{use(other)}
	check(time.Hour)
	uses = nil
	check(25 * time.Hour)
	uses = []flowdata.DNSUse{use(other)}
	check(time.Minute)
	if n := len(good.titles()); n != 2 {
		t.Errorf("messages = %q", good.titles())
	}
}
