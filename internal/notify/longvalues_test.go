package notify

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

func TestALongCountedValueIsReportedWithTheOthers(t *testing.T) {
	r := newLogRig(t)
	enable(t, r.rig, string(TemplateAuthFailed))
	at := func(m, s int) time.Time { return time.Date(2026, 12, 7, 9, m, s, 0, time.UTC) }
	r.clock.Advance(at(3, 0).Sub(r.clock.Now()))
	// The long values sort before the short one, start the same, and have a character of
	// four bytes at every place a cut could fall.
	long := strings.Repeat("\U0001F600", 500)
	r.add(t, failures(at(7, 0), long+"a", 11, "otlp")...)
	r.add(t, failures(at(7, 0), long+"b", 12, "otlp")...)
	r.add(t, failures(at(7, 0), "zz-victim", 13, "otlp")...)
	for m := 4; m <= 9; m++ {
		r.step(t, at(m, 20))
	}
	evs := r.events(t)
	subjects := map[string]bool{}
	for _, e := range evs {
		subjects[e.Subject] = true
		if n := utf8.RuneCountInString(e.Title); n > 200+50 || !utf8.ValidString(e.Title) {
			t.Errorf("title of %d characters, valid %v", n, utf8.ValidString(e.Title))
		}
	}
	if len(evs) != 3 || !subjects["logs:"+long+"a"] || !subjects["logs:"+long+"b"] || !subjects["logs:zz-victim"] {
		t.Fatalf("%d events, want one for each of three values", len(evs))
	}
	if !strings.HasSuffix(evs[0].Title, "log lines matched in 5 minutes") {
		t.Errorf("title %q", evs[0].Title)
	}
	// The mute of one leaves the other: the next time both go over, one is sent.
	if err := r.eng.store.PutNotificationMute(context.Background(), flowstore.NotificationMute{Subject: "logs:" + long + "a", Created: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	if muted, _ := r.eng.isMuted(context.Background(), "logs:"+long+"b", r.clock.Now()); muted {
		t.Error("two long values that start the same share a mute")
	}
}

func TestABuiltinMessageIsCutRatherThanLost(t *testing.T) {
	long := strings.Repeat("ü", 5000)
	for _, tpl := range templates {
		for _, k := range tpl.Kinds {
			data := k.Sample
			switch d := data.(type) {
			case SourceData:
				d.Name, d.Error = long, long
				data = d
			case NewDeviceData:
				d.Device.Name = long
				data = d
			case DNSBypassData:
				d.Device.Name = long
				data = d
			case ThresholdData:
				d.Headline, d.Rule = long, long
				data = d
			case NewDomainsData:
				d.Device.Name, d.Domains = long, []string{long}
				data = d
			case LogMatchData:
				d.Headline, d.FirstFrom = long, long
				data = d
			}
			title, body, err := k.Message.render(data)
			if err != nil || len(title) > maxTitleOutput || len(body) > maxBodyOutput || !utf8.ValidString(title+body) || title == "" || body == "" {
				t.Errorf("%s: title of %d bytes, body of %d, %v", k.Kind, len(title), len(body), err)
			}
		}
	}
}

// failingFor is an Emitter that can't record the Events of one subject.
type failingFor struct {
	subject string
	got     []string
}

var errEmit = errors.New("not recorded")

func (f *failingFor) Emit(_ context.Context, ev Event) error {
	if ev.Subject == f.subject {
		return errEmit
	}
	f.got = append(f.got, ev.Subject)
	return nil
}

func (f *failingFor) RuleOn(context.Context, TemplateID) (bool, error) { return true, nil }

func TestAnEventThatCannotBeRecordedDoesNotHoldUpTheOthers(t *testing.T) {
	ctx := context.Background()
	a, b := mustMAC("02:00:00:00:00:01"), mustMAC("3c:5a:b4:00:00:02")
	name := func(_ context.Context, m flow.MAC) DeviceRef { return DeviceRef{MAC: m.String()} }
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name     string
		bad, ok  string
		detector func(t *testing.T, e RuleEmitter) Detector
	}{
		{"New Device", a.String(), b.String(), func(_ *testing.T, e RuleEmitter) Detector {
			return &DevicesDetector{State: &memState{m: map[string]string{deviceBaselineKey: "1"}}, Emit: e, Name: name, Devices: &fakeDevices{
				spans: []flowstore.MACSpan{{MAC: a, FirstSeen: now.Add(-time.Hour)}, {MAC: b, FirstSeen: now.Add(-time.Hour)}}}}
		}},
		{"DNS bypass", a.String(), b.String(), func(_ *testing.T, e RuleEmitter) Detector {
			server := netip.MustParseAddr("198.51.100.53")
			return &DNSBypassDetector{State: &memState{m: map[string]string{}}, Emit: e, Name: name,
				Enabled: func(context.Context) (bool, error) { return true, nil },
				Sources: func() (map[netip.Addr]bool, bool) {
					return map[netip.Addr]bool{netip.MustParseAddr("192.168.88.2"): true}, true
				},
				Uses: func(context.Context, time.Time, time.Time) ([]flowdata.DNSUse, error) {
					return []flowdata.DNSUse{{MAC: a, Server: server, Port: 53, Flows: 1, Last: now}, {MAC: b, Server: server, Port: 53, Flows: 1, Last: now}}, nil
				}}
		}},
		{"Data Source failing", "s1", "s2", func(_ *testing.T, e RuleEmitter) Detector {
			failing := datasource.Health{State: datasource.StateFailing, Since: now.Add(-time.Hour), Error: "connection refused"}
			return &SourcesDetector{State: &memState{m: map[string]string{}}, Emit: e, KindTitle: func(string) string { return "AdGuard Home" },
				Sources: func() []datasource.Status {
					return []datasource.Status{{Source: datasource.Source{ID: "s1", Enabled: true}, Health: failing}, {Source: datasource.Source{ID: "s2", Enabled: true}, Health: failing}}
				}}
		}},
		{"threshold", a.String(), b.String(), func(t *testing.T, e RuleEmitter) Detector {
			r := newRig(t, "", newSink(t, 200))
			r.newRule(t, TemplateTrafficOver, map[string]string{"subject": "any_device", "amount": "100", "unit": "MB", "window": "1", "window_unit": "hours"})
			r.write(t, usage(a, "192.0.2.10", now.Add(-5*time.Minute), 150e6), usage(b, "192.0.2.11", now.Add(-5*time.Minute), 150e6))
			d := r.detector()
			d.State, d.Emit = &memState{m: map[string]string{}}, e
			return d
		}},
		{"log Rule", "logs:198.51.100.1", "logs:198.51.100.2", func(t *testing.T, e RuleEmitter) Detector {
			r := newLogRig(t)
			enable(t, r.rig, string(TemplateAuthFailed))
			r.add(t, failures(now.Add(-2*time.Minute), "198.51.100.1", 11, "otlp")...)
			r.add(t, failures(now.Add(-2*time.Minute), "198.51.100.2", 11, "otlp")...)
			r.det.State, r.det.Emit = &memState{m: map[string]string{}}, e
			return r.det
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &failingFor{subject: tc.bad}
			d := tc.detector(t, e)
			if err := d.Check(ctx, now); err != nil && !errors.Is(err, errEmit) {
				t.Fatal(err)
			}
			if !slices.Equal(e.got, []string{tc.ok}) {
				t.Fatalf("recorded %q, want %q", e.got, tc.ok)
			}
			// The one that failed is tried again, and the other isn't reported twice.
			e.subject, e.got = "", nil
			if err := d.Check(ctx, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(e.got, []string{tc.bad}) {
				t.Errorf("recorded %q at the next check, want %q", e.got, tc.bad)
			}
		})
	}
}
