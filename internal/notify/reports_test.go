package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestScheduleDaylightSavingTime(t *testing.T) {
	berlin := mustLoc(t, "Europe/Berlin")
	cases := []struct {
		name      string
		s         Schedule
		start     time.Time
		days      int
		wantHours map[string]float64 // period start (local date) -> length
	}{
		{"daily across spring forward", Schedule{Frequency: Daily, AtMinute: 2*60 + 30}, time.Date(2026, 3, 26, 0, 0, 0, 0, berlin), 8,
			map[string]float64{"2026-03-29": 23, "2026-03-28": 24, "2026-03-30": 24}},
		{"daily across fall back", Schedule{Frequency: Daily, AtMinute: 2*60 + 30}, time.Date(2026, 10, 22, 0, 0, 0, 0, berlin), 8,
			map[string]float64{"2026-10-25": 25, "2026-10-24": 24, "2026-10-26": 24}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Step through the days an hour at a time: each local day fires once, and the
			// periods follow each other without a gap or an overlap.
			var runs []time.Time
			var prev Period
			for now := c.start; now.Before(c.start.AddDate(0, 0, c.days)); now = now.Add(time.Hour) {
				run := c.s.Latest(now, berlin)
				if run.After(now) {
					t.Fatalf("Latest(%v) = %v is in the future", now, run)
				}
				if len(runs) == 0 || !run.Equal(runs[len(runs)-1]) {
					runs = append(runs, run)
					p := c.s.PeriodOf(run, berlin)
					if prev.To != (time.Time{}) && !p.From.Equal(prev.To) {
						t.Errorf("period %v starts at %v, after the last ended at %v", run, p.From, prev.To)
					}
					prev = p
					if want, ok := c.wantHours[p.From.In(berlin).Format("2006-01-02")]; ok {
						if got := p.To.Sub(p.From).Hours(); got != want {
							t.Errorf("the period of %v is %v hours, want %v", p.From.In(berlin).Format("2006-01-02"), got, want)
						}
					}
				}
			}
			if len(runs) < c.days-1 || len(runs) > c.days+1 {
				t.Errorf("%d runs in %d days: %v", len(runs), c.days, runs)
			}
			for i := 1; i < len(runs); i++ {
				ly, lm, ld := runs[i-1].In(berlin).Date()
				y, m, d := runs[i].In(berlin).Date()
				if time.Date(ly, lm, ld+1, 0, 0, 0, 0, berlin) != time.Date(y, m, d, 0, 0, 0, 0, berlin) {
					t.Errorf("runs %v and %v are not on consecutive days", runs[i-1], runs[i])
				}
			}
		})
	}
}

func TestScheduleWeeklyAndMonthly(t *testing.T) {
	berlin := mustLoc(t, "Europe/Berlin")
	weekly := Schedule{Frequency: Weekly, Weekday: time.Monday, AtMinute: 8 * 60}
	now := time.Date(2026, 3, 30, 9, 0, 0, 0, berlin) // the Monday the clocks went forward the day before
	run := weekly.Latest(now, berlin)
	if want := time.Date(2026, 3, 30, 8, 0, 0, 0, berlin); !run.Equal(want) {
		t.Fatalf("weekly run = %v, want %v", run, want)
	}
	p := weekly.PeriodOf(run, berlin)
	if p.From != time.Date(2026, 3, 23, 0, 0, 0, 0, berlin) || p.To != time.Date(2026, 3, 30, 0, 0, 0, 0, berlin) {
		t.Errorf("weekly period = %v to %v", p.From, p.To)
	}
	if got := p.To.Sub(p.From); got != 7*24*time.Hour-time.Hour {
		t.Errorf("the week of the change is %v long, want 167h", got)
	}
	// Before 08:00 on the Monday the last run was the Monday before.
	if got := weekly.Latest(time.Date(2026, 3, 30, 7, 0, 0, 0, berlin), berlin); !got.Equal(time.Date(2026, 3, 23, 8, 0, 0, 0, berlin)) {
		t.Errorf("Latest before the time = %v", got)
	}
	monthly := Schedule{Frequency: Monthly, AtMinute: 6 * 60}
	run = monthly.Latest(time.Date(2026, 11, 1, 5, 0, 0, 0, berlin), berlin)
	if mp := monthly.PeriodOf(run, berlin); mp.From != time.Date(2026, 9, 1, 0, 0, 0, 0, berlin) || mp.To != time.Date(2026, 10, 1, 0, 0, 0, 0, berlin) {
		t.Errorf("monthly period = %v to %v", mp.From, mp.To)
	}
	if got := monthly.Next(time.Date(2026, 12, 15, 0, 0, 0, 0, berlin), berlin); !got.Equal(time.Date(2027, 1, 1, 6, 0, 0, 0, berlin)) {
		t.Errorf("monthly Next = %v", got)
	}
}

// reportRig is Reports on a real Flow Store with webhook Channels, and a clock.
type reportRig struct {
	*env
	rep   *Reports
	clock *clock
	sink  *sink
	chID  string
	wm    time.Duration
}

func newReportRig(t *testing.T, now time.Time, loc *time.Location) *reportRig {
	t.Helper()
	r := &reportRig{env: newEnv(t, ""), clock: &clock{t: now}, sink: nil}
	r.sink = newSink(t, 200)
	st, err := r.m.Create(context.Background(), Input{Kind: "webhook", Name: "Hook", Enabled: true, Settings: map[string]string{"url": r.sink.srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	r.chID = st.ID
	r.rep = r.restart(loc)
	return r
}

// restart makes new Reports over the same stores: what a restart of Flowmon does.
func (r *reportRig) restart(loc *time.Location) *Reports {
	return NewReports(ReportOptions{Store: r.store, Channels: r.m, Now: r.clock.Now, Location: loc, Watermark: func() time.Duration { return r.wm },
		PublicURL: func() string { return "https://flowmon.example" }, Backoff: []time.Duration{time.Minute, 5 * time.Minute},
		Sources: ReportSources{
			WAN: func(_ context.Context, from, to time.Time) (*WANUsage, error) {
				return &WANUsage{InBytes: 3e9, OutBytes: 1e9, PeakAt: from.Add(time.Hour), PeakInBps: 80e6, PeakOutBps: 5e6,
					Points: []UsagePoint{{T: from.Add(time.Hour), InBytes: 3e9, OutBytes: 1e9}}}, nil
			},
			Top: func(_ context.Context, q flowdata.TopQuery) (flowdata.TopResult, error) {
				return flowdata.TopResult{Items: []flowdata.TopItem{{Host: "192.0.2.10", Mac: "", TotalBytes: 2e9, ReceivedBytes: 1.5e9, SentBytes: 5e8, Country: "DE", ASN: 64500, ASNOrg: "Example Net"}}}, nil
			},
		}})
}

func (r *reportRig) input() ReportInput {
	return ReportInput{Name: "Morning", Enabled: true, Frequency: Daily, At: "08:00", Sections: []Section{SectionWAN, SectionDevices},
		Recipients: []string{r.chID}}
}

func TestReportSentOnceAtItsTime(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	if _, err := r.rep.Create(ctx, r.input()); err != nil {
		t.Fatal(err)
	}
	// Creating a Report doesn't send the period that ended before it.
	_ = r.rep.Check(ctx, r.clock.Now())
	if got := r.sink.titles(); len(got) != 0 {
		t.Fatalf("sent before its time: %v", got)
	}
	r.clock.Advance(90 * time.Minute) // 08:30
	for range 3 {
		if err := r.rep.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	got := r.sink.titles()
	if len(got) != 1 || got[0] != "Morning: Sun 6 Dec 2026" {
		t.Fatalf("titles = %q, want one report for Sunday 6 December", got)
	}
	if !strings.Contains(r.sink.got[0].Body, "Downloaded **3 GB**, uploaded **1 GB**") || strings.Contains(r.sink.got[0].Body, "cid:") {
		t.Errorf("chat body = %q", r.sink.got[0].Body)
	}
	if !strings.Contains(r.sink.got[0].Link, "from=2026-12-06T00:00:00Z&to=2026-12-07T00:00:00Z") {
		t.Errorf("link = %q, want the exact window", r.sink.got[0].Link)
	}
	// The next day's report is a new period.
	r.clock.Advance(24 * time.Hour)
	_ = r.rep.Check(ctx, r.clock.Now())
	if got := r.sink.titles(); len(got) != 2 || got[1] != "Morning: Mon 7 Dec 2026" {
		t.Errorf("titles = %q", got)
	}
}

func TestReportSurvivesARestartWithoutSendingTwice(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	if _, err := r.rep.Create(ctx, r.input()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(90 * time.Minute)
	_ = r.rep.Check(ctx, r.clock.Now())
	// Flowmon restarts at 09:00 and again at 10:00.
	for range 2 {
		r.clock.Advance(time.Hour)
		r.rep = r.restart(time.UTC)
		_ = r.rep.Check(ctx, r.clock.Now())
	}
	if got := r.sink.titles(); len(got) != 1 {
		t.Fatalf("%d messages after restarts, want 1: %v", len(got), got)
	}
}

func TestMissedReportIsSentOnceAtStart(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	weekly := r.input()
	weekly.Frequency, weekly.Weekday, weekly.Name = Weekly, int(time.Monday), "Weekly"
	if _, err := r.rep.Create(ctx, weekly); err != nil {
		t.Fatal(err)
	}
	// Flowmon is down for 3 weeks, over three Mondays at 08:00, and starts on a Thursday.
	r.clock.Advance(24*21*time.Hour + 3*24*time.Hour)
	r.rep = r.restart(time.UTC)
	for range 3 {
		_ = r.rep.Check(ctx, r.clock.Now())
	}
	got := r.sink.titles()
	if len(got) != 1 || got[0] != "Weekly: 21 Dec – 27 Dec 2026" {
		t.Fatalf("titles = %q, want only the last complete week", got)
	}
}

func TestReportWaitsForTheWatermark(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 6, 23, 0, 0, 0, time.UTC), time.UTC)
	r.wm = 10 * time.Minute
	in := r.input()
	in.At = "00:00"
	if _, err := r.rep.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(time.Hour + 5*time.Minute) // 00:05, the period ended 5 minutes ago
	_ = r.rep.Check(ctx, r.clock.Now())
	if got := r.sink.titles(); len(got) != 0 {
		t.Fatalf("sent inside the watermark: %v", got)
	}
	r.clock.Advance(6 * time.Minute)
	_ = r.rep.Check(ctx, r.clock.Now())
	if got := r.sink.titles(); len(got) != 1 {
		t.Fatalf("titles = %v, want one after the watermark", got)
	}
}

func TestReportRetriesAFailedSend(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	r.sink.status = 500
	if _, err := r.rep.Create(ctx, r.input()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(90 * time.Minute)
	_ = r.rep.Check(ctx, r.clock.Now())
	views, _ := r.rep.List(ctx)
	if it := views[0].LastRun.Items[0]; it.State != "pending" || it.Attempts != 1 || !strings.Contains(it.Error, "500") {
		t.Fatalf("after a failure: %+v", it)
	}
	r.sink.mu.Lock()
	r.sink.status = 200
	r.sink.mu.Unlock()
	_ = r.rep.Check(ctx, r.clock.Now()) // too early to retry
	if len(r.sink.titles()) != 0 {
		t.Fatal("retried before the backoff")
	}
	r.clock.Advance(time.Minute)
	r.rep = r.restart(time.UTC) // the retry survives a restart
	_ = r.rep.Check(ctx, r.clock.Now())
	_ = r.rep.Check(ctx, r.clock.Now())
	if got := r.sink.titles(); len(got) != 1 {
		t.Fatalf("titles = %v, want one", got)
	}
	views, _ = r.rep.List(ctx)
	if it := views[0].LastRun.Items[0]; it.State != "sent" || it.Attempts != 2 {
		t.Errorf("after the retry: %+v", it)
	}
}

// A Report's failed message keeps its diagnosis, as a delivery of an Event does, so the
// Reports tab can say why in words and not as the far end's raw answer.
func TestReportKeepsTheDiagnosisOfAFailedSend(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	r.sink.status = 403
	if _, err := r.rep.Create(ctx, r.input()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(90 * time.Minute)
	_ = r.rep.Check(ctx, r.clock.Now())
	r.rep = r.restart(time.UTC) // the diagnosis is stored, not made again from the text
	views, _ := r.rep.List(ctx)
	it := views[0].LastRun.Items[0]
	if it.State != "pending" || it.Diagnosis == nil || it.Diagnosis.Code != diagnosis.CredentialsRejected || it.Diagnosis.Raw != it.Error {
		t.Fatalf("after a 403: %+v, diagnosis %+v", it, it.Diagnosis)
	}
	r.sink.mu.Lock()
	r.sink.status = 200
	r.sink.mu.Unlock()
	r.clock.Advance(time.Hour)
	_ = r.rep.Check(ctx, r.clock.Now())
	_ = r.rep.Check(ctx, r.clock.Now())
	views, _ = r.rep.List(ctx)
	if it := views[0].LastRun.Items[0]; it.State != "sent" || it.Diagnosis != nil {
		t.Errorf("after the retry: %+v", it)
	}
}

func TestSwitchedOffReportDoesNotSendStalePeriodWhenSwitchedOn(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	in := r.input()
	v, err := r.rep.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Enabled = false
	if _, err := r.rep.Update(ctx, v.ID, in); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(26 * time.Hour) // 09:00 the next day: the 08:00 times passed while off
	_ = r.rep.Check(ctx, r.clock.Now())
	in.Enabled = true
	if _, err := r.rep.Update(ctx, v.ID, in); err != nil {
		t.Fatal(err)
	}
	_ = r.rep.Check(ctx, r.clock.Now())
	if got := r.sink.titles(); len(got) != 0 {
		t.Fatalf("a stale period was sent: %v", got)
	}
}

func TestSendNowChangesNothingTheScheduleRemembers(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	v, err := r.rep.Create(ctx, r.input())
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.rep.SendNow(ctx, v.ID)
	if err != nil || len(res) != 1 || !res[0].OK {
		t.Fatalf("SendNow = %+v, %v", res, err)
	}
	if got := r.sink.titles(); len(got) != 1 || got[0] != "Morning: Sun 6 Dec 2026" {
		t.Fatalf("send now sent %q, want the last complete period", got)
	}
	r.clock.Advance(90 * time.Minute)
	_ = r.rep.Check(ctx, r.clock.Now())
	if got := r.sink.titles(); len(got) != 2 {
		t.Errorf("the scheduled send is gone after Send now: %v", got)
	}
	if _, err := r.rep.SendNow(ctx, "nope"); !errors.Is(err, ErrNoReport) {
		t.Errorf("SendNow of nothing = %v", err)
	}
}

func TestReportMessageTemplatesAreSandboxed(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	in := r.input()
	in.Title = "{{.Name}} for {{time .From \"2 Jan\"}}"
	in.Intro = "Hello from {{.Frequency}} report."
	v, err := r.rep.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.rep.SendNow(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if got := r.sink.got[0]; got.Title != "Morning for 6 Dec" || !strings.HasPrefix(got.Body, "Hello from daily report.") {
		t.Errorf("message = %q / %q", got.Title, got.Body)
	}
	for _, bad := range []struct{ title, intro, field string }{
		{"{{.Nope}}", "", "title"},
		{"{{call .Name}}", "", "title"},
		{"", "{{range .Name}}x{{end}}", "intro"},
		{"{{define \"x\"}}y{{end}}", "", "title"},
	} {
		in.Title, in.Intro = bad.title, bad.intro
		_, err := r.rep.Create(ctx, in)
		var inv *InvalidError
		if !errors.As(err, &inv) || inv.Field != bad.field {
			t.Errorf("Create(%q, %q) = %v, want an error on %s", bad.title, bad.intro, err, bad.field)
		}
	}
}

func TestReportInputIsChecked(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	for name, mod := range map[string]func(*ReportInput){
		"name":       func(i *ReportInput) { i.Name = " " },
		"at":         func(i *ReportInput) { i.At = "25:00" },
		"frequency":  func(i *ReportInput) { i.Frequency = "hourly" },
		"weekday":    func(i *ReportInput) { i.Weekday = 9 },
		"sections":   func(i *ReportInput) { i.Sections = nil },
		"recipients": func(i *ReportInput) { i.Recipients = []string{"gone"} },
	} {
		in := r.input()
		mod(&in)
		_, err := r.rep.Create(ctx, in)
		var inv *InvalidError
		if !errors.As(err, &inv) || inv.Field != name {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestReportSectionsReadTheEventLog(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	rules := []flowstore.NotificationRule{
		{ID: "new_device", Template: "new_device", Params: "{}", Recipients: "[]", Enabled: true, Builtin: true, Created: r.clock.Now(), Updated: r.clock.Now()},
		{ID: "source_unhealthy", Template: "source_unhealthy", Params: "{}", Recipients: "[]", Enabled: true, Builtin: true, Created: r.clock.Now(), Updated: r.clock.Now()},
		{ID: "dns_bypass", Template: "dns_bypass", Params: "{}", Recipients: "[]", Enabled: true, Builtin: true, Created: r.clock.Now(), Updated: r.clock.Now()},
	}
	for _, ru := range rules {
		if _, err := r.store.AddNotificationRule(ctx, ru); err != nil {
			t.Fatal(err)
		}
	}
	add := func(id, rule, kind, subject string, at time.Time, data any) {
		b, _ := json.Marshal(data)
		if err := r.store.AddNotificationEvent(ctx, flowstore.NotificationEvent{ID: id, At: at, Rule: rule, Kind: kind, Subject: subject, Title: "t", Body: "b", Payload: string(b)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	add("1", "new_device", KindNewDevice, "aa", day.Add(3*time.Hour), NewDeviceData{Device: DeviceRef{MAC: "aa:bb:cc:dd:ee:01", Name: "Camera"}})
	add("source:src1:unhealthy:1", "source_unhealthy", KindSourceUnhealthy, "src1", day.Add(10*time.Hour), SourceData{Name: "AdGuard"})
	add("source:src1:recovered:1", "source_unhealthy", KindSourceRecovered, "src1", day.Add(10*time.Hour+30*time.Minute), SourceData{Name: "AdGuard"})
	add("source:src1:unhealthy:2", "source_unhealthy", KindSourceUnhealthy, "src1", day.Add(23*time.Hour), SourceData{Name: "AdGuard"})
	if err := r.store.SetNotificationState(ctx, map[string]string{"source:src1": "unhealthy:2"}); err != nil {
		t.Fatal(err)
	}
	add("5", "new_device", KindNewDevice, "bb", day.Add(-time.Hour), NewDeviceData{Device: DeviceRef{MAC: "aa:bb:cc:dd:ee:02", Name: "Outside"}})

	// One bypass began in the period and one before it; both have their daily Event.
	add("6", "dns_bypass", KindDNSBypass, "tv", day.Add(time.Hour), DNSBypassData{Server: "198.51.100.1", Since: "2026-12-06T01:00:00Z"})
	add("7", "dns_bypass", KindDNSBypass, "tv", day.Add(2*time.Hour), DNSBypassData{Server: "198.51.100.1", Since: "2026-12-06T01:00:00Z", Ongoing: true})
	add("8", "dns_bypass", KindDNSBypass, "phone", day.Add(2*time.Hour), DNSBypassData{Server: "198.51.100.1", Since: "2026-12-04T01:00:00Z", Ongoing: true})

	d := reportDef{ID: "x", Name: "N", Schedule: Schedule{Frequency: Daily}, Sections: []Section{SectionNew, SectionNotifications, SectionHealth, SectionDevices, SectionDestinations}}
	b, err := r.rep.build(ctx, d, Period{From: day, To: day.Add(24 * time.Hour)}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"New Devices (1)", "Camera", "**New Device**: 1", "**Data Source failing or recovered**: 3",
		"**DNS that bypasses AdGuard Home**: 1", "1 Device or Local Host that bypassed AdGuard Home before still does.",
		"**Data Source AdGuard** for 30 minutes", "**Data Source AdGuard** for 1 hour, from Sun 6 Dec 23:00, still the case",
		"**192.0.2.10**: 2 GB (down 1.5 GB, up 500 MB)", "**Example Net (AS64500)**: 2 GB", "**DE**: 2 GB",
	} {
		if !strings.Contains(b.Full, want) {
			t.Errorf("the report lacks %q:\n%s", want, b.Full)
		}
	}
	if strings.Contains(b.Full, "Outside") {
		t.Error("an Event from before the period is in it")
	}
}

func TestReportEmailCarriesTheChartInline(t *testing.T) {
	ctx := context.Background()
	f := startFakeSMTP(t, &fakeSMTP{})
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	st, err := r.m.Create(ctx, Input{Kind: "email", Name: "Mail", Enabled: true, Settings: emailSettings(f, "none")})
	if err != nil {
		t.Fatal(err)
	}
	in := r.input()
	in.Recipients = []string{st.ID}
	v, err := r.rep.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := r.rep.SendNow(ctx, v.ID); err != nil || !res[0].OK {
		t.Fatalf("SendNow = %+v, %v", res, err)
	}
	mails := f.sent()
	if len(mails) != 1 {
		t.Fatalf("%d mails", len(mails))
	}
	msg, err := mail.ReadMessage(strings.NewReader(strings.ReplaceAll(mails[0].Data, "\r\n", "\n")))
	if err != nil {
		t.Fatal(err)
	}
	typ, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if typ != "multipart/related" {
		t.Fatalf("content type = %q", typ)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var types []string
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		pt, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		types = append(types, pt)
		if pt == "image/png" {
			if p.Header.Get("Content-ID") != "<wan-usage>" {
				t.Errorf("content id = %q", p.Header.Get("Content-ID"))
			}
		}
		_, _ = io.Copy(io.Discard, p)
	}
	if strings.Join(types, ",") != "multipart/alternative,image/png" {
		t.Errorf("parts = %v", types)
	}
	if !strings.Contains(mails[0].Data, "cid:wan-usage") {
		t.Error("the HTML does not reference the chart")
	}
}

func TestChartIsAPNG(t *testing.T) {
	b, err := chartPNG([]Bar{{In: 3, Out: 1}, {In: 0, Out: 0}, {In: 2, Out: 2}})
	if err != nil || len(b) < 100 || string(b[1:4]) != "PNG" {
		t.Fatalf("chart = %d bytes, %v", len(b), err)
	}
	if _, err := chartPNG(nil); err != nil {
		t.Fatal(err)
	}
}
