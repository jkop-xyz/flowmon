package notify

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

type seenRig struct {
	*rig
	d    *FirstSeenDetector
	good *sink
}

func newSeenRig(t *testing.T, learningDays int) *seenRig {
	t.Helper()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	// First-time Rules start off; these tests are about what they do once switched on.
	on := true
	for _, id := range []TemplateID{TemplateNewDestination, TemplateNewInboundPort} {
		if _, err := r.eng.UpdateRule(context.Background(), string(id), RuleUpdate{Enabled: &on}); err != nil {
			t.Fatal(err)
		}
	}
	s := &seenRig{rig: r, good: good}
	s.d = &FirstSeenDetector{State: r.store, Emit: r.eng, Seen: r.store,
		Name: func(_ context.Context, m flow.MAC) DeviceRef {
			return DeviceRef{MAC: m.String(), Name: map[flow.MAC]string{tv: "Living room TV", nas: "NAS"}[m]}
		},
		ASNOwner:     func(asn uint32) string { return map[uint32]string{64502: "Example Networks"}[asn] },
		Watermark:    func() time.Duration { return 3 * time.Minute },
		LearningDays: func() int { return learningDays }}
	return s
}

var (
	tv  = flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 1}
	nas = flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 2}
)

// flowAt writes one Flow of mac's that ended at t.
func (s *seenRig) flowAt(t *testing.T, mac flow.MAC, dir flow.Direction, at time.Time, asn uint32, country string, localPort uint16) {
	t.Helper()
	f := flow.Flow{Exporter: netip.MustParseAddr("192.0.2.1"), Received: at, ExportTime: at, Start: at.Add(-time.Second), End: at,
		Src: netip.MustParseAddr("192.168.88.20"), Dst: netip.MustParseAddr("198.51.100.7"), SrcPort: 50000, DstPort: 443, Protocol: 6, Bytes: 1000, Packets: 2,
		Direction: dir, Local: netip.MustParseAddr("192.168.88.20"), Peer: netip.MustParseAddr("198.51.100.7"),
		LocalPort: 50000, PeerPort: 443, PeerASN: asn, PeerCountry: country, LocalMAC: mac, Fields: []byte{0}}
	if localPort != 0 {
		f.LocalPort, f.PeerPort = localPort, 50000
	}
	if err := s.store.Write(context.Background(), []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
}

func (s *seenRig) check(t *testing.T) {
	t.Helper()
	if err := s.d.Check(context.Background(), s.clock.Now()); err != nil {
		t.Fatal(err)
	}
	s.clock.Advance(BatchWindow)
	s.eng.Deliver(context.Background())
	s.clock.Advance(-BatchWindow)
}

// First-time detection is there to switch on: none of its Rules start on.
func TestFirstTimeRulesStartOff(t *testing.T) {
	r := newRig(t, "", newSink(t, 200))
	rules, err := r.eng.Rules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []TemplateID{TemplateNewDestination, TemplateNewDomain, TemplateNewInboundPort} {
		i := slices.IndexFunc(rules, func(v RuleView) bool { return v.ID == string(id) })
		if i < 0 || rules[i].Enabled {
			t.Errorf("%s: found %v, on %v", id, i >= 0, i >= 0 && rules[i].Enabled)
		}
	}
}

func TestFirstTimeEventsComeOnlyFromRollupsBehindTheWatermark(t *testing.T) {
	s := newSeenRig(t, 1)
	now := s.clock.Now() // 09:00
	// Three days of history for two Devices.
	for _, mac := range []flow.MAC{tv, nas} {
		s.flowAt(t, mac, flow.DirectionOutbound, now.Add(-72*time.Hour), 64500, "DE", 0)
		s.flowAt(t, mac, flow.DirectionOutbound, now.Add(-30*time.Hour), 64500, "DE", 0)
	}
	s.check(t) // backfills, sends nothing
	eq(t, s.good.titles(), []string{})

	s.clock.Advance(20 * time.Minute) // 09:20, settled up to 09:17
	s.flowAt(t, tv, flow.DirectionOutbound, now.Add(10*time.Minute), 64502, "NL", 0)
	s.flowAt(t, tv, flow.DirectionOutbound, now.Add(11*time.Minute), 64503, "NL", 0)
	s.flowAt(t, nas, flow.DirectionInbound, now.Add(12*time.Minute), 64500, "DE", 22)
	// Ahead of the Watermark: the 09:19 bucket may still change.
	s.flowAt(t, tv, flow.DirectionOutbound, now.Add(19*time.Minute), 64504, "FR", 0)
	// A Device with no history is a new Device, not a first-time destination.
	stranger := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 9}
	s.flowAt(t, stranger, flow.DirectionOutbound, now.Add(10*time.Minute), 64505, "SE", 0)
	s.check(t)
	eq(t, s.good.titles(), []string{"Living room TV talked to 2 new ASN Owners and a new country", "NAS received a new inbound Service Port"})
	var body string
	for _, m := range s.good.got {
		if strings.HasPrefix(m.Title, "Living") {
			body = m.Body
		}
	}
	for _, want := range []string{"Example Networks (AS64502)", "AS64503", "Country NL"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q: %s", want, body)
		}
	}
	if strings.Contains(body, "64504") || strings.Contains(body, "FR") {
		t.Errorf("a bucket ahead of the Watermark was reported: %s", body)
	}

	// Once it is behind the Watermark it is recorded, once. The TV was told about
	// something 10 minutes ago, so this one waits in the log, within the cooldown.
	s.clock.Advance(10 * time.Minute)
	s.check(t)
	s.clock.Advance(time.Hour)
	s.check(t)
	evs := s.events(t)
	if len(evs) != 3 || len(evs[0].Deliveries) != 1 || evs[0].Deliveries[0].Reason != ReasonCooldown || !strings.Contains(evs[0].Body, "AS64504") {
		t.Errorf("events = %+v", evs)
	}
	eq(t, s.good.titles(), []string{"Living room TV talked to 2 new ASN Owners and a new country", "NAS received a new inbound Service Port"})
}

func TestFirstTimeEventsAreRecordedButNotSentWhileLearning(t *testing.T) {
	s := newSeenRig(t, 7)
	now := s.clock.Now()
	s.flowAt(t, tv, flow.DirectionOutbound, now.Add(-30*time.Hour), 64500, "DE", 0)
	s.check(t)
	s.clock.Advance(20 * time.Minute)
	s.flowAt(t, tv, flow.DirectionOutbound, now.Add(10*time.Minute), 64502, "NL", 0)
	s.check(t)
	eq(t, s.good.titles(), []string{})
	evs := s.events(t)
	if len(evs) != 1 || len(evs[0].Deliveries) != 1 || evs[0].Deliveries[0].Reason != ReasonLearning {
		t.Fatalf("events = %+v", evs)
	}

	// Learning ends 7 days after the first Flows (30 hours ago), and the setting is read at each check.
	s.d.LearningDays = func() int { return 0 }
	s.clock.Advance(time.Hour)
	s.flowAt(t, tv, flow.DirectionOutbound, s.clock.Now().Add(-10*time.Minute), 64506, "IT", 0)
	s.clock.Advance(10 * time.Minute)
	s.check(t)
	eq(t, s.good.titles(), []string{"Living room TV talked to a new ASN Owner and a new country"})
}

func TestFirstTimeBackfillRunsOnce(t *testing.T) {
	s := newSeenRig(t, 0)
	now := s.clock.Now()
	s.flowAt(t, tv, flow.DirectionOutbound, now.Add(-48*time.Hour), 64500, "DE", 0)
	s.check(t)
	// A second detector on the same store, as after a restart, doesn't backfill again or
	// repeat anything.
	s.flowAt(t, tv, flow.DirectionOutbound, now.Add(-47*time.Hour), 64501, "FR", 0)
	s.clock.Advance(2 * time.Hour)
	s.check(t)
	eq(t, s.good.titles(), []string{})
	before := len(s.events(t))
	s.check(t)
	if len(s.events(t)) != before {
		t.Error("a repeated check recorded more Events")
	}
}

func TestWhatAMergedMACDidBeforeIsNotNew(t *testing.T) {
	ctx := context.Background()
	s := newSeenRig(t, 0)
	start := s.clock.Now()
	s.flowAt(t, tv, flow.DirectionOutbound, start.Add(-5*24*time.Hour), 64501, "DE", 0)
	s.flowAt(t, nas, flow.DirectionOutbound, start.Add(-5*24*time.Hour), 64502, "US", 0)
	s.check(t)
	if err := s.store.MergeDevice(ctx, nas, tv, "user", s.clock.Now()); err != nil {
		t.Fatal(err)
	}
	s.flowAt(t, nas, flow.DirectionOutbound, s.clock.Now(), 64502, "US", 0)
	s.clock.Advance(10 * time.Minute)
	s.check(t)
	eq(t, s.good.titles(), nil)

	// What the merged MAC does first while merged is news once, about the Device.
	s.flowAt(t, nas, flow.DirectionOutbound, s.clock.Now(), 64503, "US", 0)
	s.clock.Advance(10 * time.Minute)
	s.check(t)
	if got := s.good.titles(); len(got) != 1 || !strings.Contains(got[0], "Living room TV") {
		t.Fatalf("messages = %q, want one about the TV", got)
	}
	// Split off again, it isn't news a second time.
	if err := s.store.SplitDevice(ctx, nas); err != nil {
		t.Fatal(err)
	}
	s.clock.Advance(2 * time.Hour)
	s.flowAt(t, nas, flow.DirectionOutbound, s.clock.Now(), 64503, "US", 0)
	s.clock.Advance(10 * time.Minute)
	s.check(t)
	if got := s.good.titles(); len(got) != 1 {
		t.Errorf("after the split: messages = %q", got)
	}
}
