package notify

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
)

type logRig struct {
	*rig
	logs logstore.Engine
	det  *LogsDetector
	sink *sink
}

func newLogRig(t *testing.T) *logRig {
	t.Helper()
	s := newSink(t, 200)
	r := newRig(t, "", s)
	logs, err := logduckdb.Open(context.Background(), filepath.Join(t.TempDir(), "logs.duckdb"), logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logs.Close() })
	r.eng.logs = logs
	return &logRig{rig: r, logs: logs, sink: s, det: &LogsDetector{State: r.store, Emit: r.eng, Rules: r.store, Logs: logs}}
}

func (r *logRig) add(t *testing.T, ls ...logstore.LogLine) {
	t.Helper()
	if err := r.logs.Append(context.Background(), ls); err != nil {
		t.Fatal(err)
	}
}

// step moves the fake clock to to and checks the detector, as the minute ticker would.
func (r *logRig) step(t *testing.T, to time.Time) {
	t.Helper()
	r.clock.Advance(to.Sub(r.clock.Now()))
	if err := r.det.Check(context.Background(), to); err != nil {
		t.Fatal(err)
	}
}

func failures(at time.Time, ip string, n int, source string) []logstore.LogLine {
	var out []logstore.LogLine
	for i := range n {
		out = append(out, logstore.LogLine{Time: at.Add(time.Duration(i) * time.Second), Source: source, Host: "mail", App: "stalwart",
			Severity: logstore.Info, Message: "Authentication failed", Fields: map[string]string{"event": "auth.failed", "remoteIp": ip}})
	}
	return out
}

func enable(t *testing.T, r *rig, id string) {
	t.Helper()
	on := true
	ids := r.channelIDs()
	if _, err := r.eng.UpdateRule(context.Background(), id, RuleUpdate{Enabled: &on, Recipients: &ids}); err != nil {
		t.Fatal(err)
	}
}

func TestBuiltinLogRulesExistAndAreOff(t *testing.T) {
	r := newLogRig(t)
	views, err := r.eng.Rules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"log_errors":  "When more than 5 log lines (severity error or worse) arrive in 5 minutes, per Data Source.",
		"auth_failed": "When more than 10 log lines (field event=auth.failed) arrive in 5 minutes, per remoteIp.",
	}
	for _, v := range views {
		if s, ok := want[v.ID]; ok {
			if v.Enabled || !v.Builtin || v.Sentence != s {
				t.Errorf("%s: enabled %v builtin %v sentence %q", v.ID, v.Enabled, v.Builtin, v.Sentence)
			}
			delete(want, v.ID)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing built-in Rules %v", want)
	}
}

// 11 failures from one IP in 5 minutes fire once; the link opens exactly those lines and
// the Preview names the same minute and count.
func TestAuthFailuresFireOnceAndPreviewAgrees(t *testing.T) {
	ctx := context.Background()
	r := newLogRig(t)
	enable(t, r.rig, string(TemplateAuthFailed))
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 7, h, m, s, 0, time.UTC) }
	r.clock.Advance(at(9, 3, 0).Sub(r.clock.Now()))

	r.add(t, failures(at(9, 7, 0), "198.51.100.7", 11, "otlp")...)
	r.add(t, failures(at(9, 7, 0), "198.51.100.8", 10, "otlp")...) // not more than 10
	r.add(t, failures(at(9, 7, 5), "198.51.100.9", 30, logstore.FlowmonSource)...)
	r.add(t, logstore.LogLine{Time: at(9, 7, 0), Source: "otlp", Message: "delivered", Fields: map[string]string{"event": "delivery.delivered", "remoteIp": "198.51.100.7"}})

	for m := 4; m <= 20; m++ {
		r.step(t, at(9, m, 20))
	}
	evs := r.events(t)
	if len(evs) != 1 {
		t.Fatalf("%d events, want 1: %+v", len(evs), evs)
	}
	ev := evs[0]
	if ev.Subject != "logs:198.51.100.7" || ev.Title != "198.51.100.7: 11 log lines matched in 5 minutes" || !strings.Contains(ev.Body, "Authentication failed") {
		t.Errorf("event %q about %q: %s", ev.Title, ev.Subject, ev.Body)
	}
	eq(t, states(evs), []string{"A:pending"})

	// The link opens the lines of that window and filter, read as the Logs page would.
	if ev.Link == nil {
		t.Fatal("no link")
	}
	u, err := url.Parse(ev.Link.Path)
	if err != nil || u.Path != "/logs" {
		t.Fatalf("link %q: %v", ev.Link.Path, err)
	}
	q := u.Query()
	f := logstore.Filter{Fields: map[string]string{}, ExcludeSources: []string{logstore.FlowmonSource}}
	f.From, _ = time.Parse(time.RFC3339, q.Get("from"))
	f.To, _ = time.Parse(time.RFC3339, q.Get("to"))
	for _, kv := range q["field"] {
		k, v, _ := strings.Cut(kv, "=")
		f.Fields[k] = v
	}
	f.Limit = 100
	page, err := r.logs.Search(ctx, f, "")
	if err != nil || len(page.Lines) != 11 {
		t.Fatalf("the link opens %d lines, %v; want 11", len(page.Lines), err)
	}
	for _, l := range page.Lines {
		if l.Fields["remoteIp"] != "198.51.100.7" {
			t.Errorf("the link opens a line of %s", l.Fields["remoteIp"])
		}
	}

	// The Preview over the same lines says the same.
	p, err := r.eng.PreviewRule(ctx, PreviewInput{Template: TemplateAuthFailed})
	if err != nil {
		t.Fatal(err)
	}
	// The lines are all in minute 09:07, so the window that ends at 09:08 is the first to hold 11.
	if p.Sent != 1 || p.Held != 0 || len(p.Fires) != 1 || p.Fires[0].Subject != "198.51.100.7" || p.Fires[0].Measured != "11 lines" ||
		!p.Fires[0].Time.Equal(at(9, 8, 0)) {
		t.Errorf("preview %+v", p)
	}
	if p.DataSince == nil {
		t.Error("preview has no data since")
	}
}

func TestLogRuleQuietUntilDroppedThenCooldown(t *testing.T) {
	r := newLogRig(t)
	rule := r.newRule(t, TemplateLogMatch, map[string]string{"filter": "severity=error", "count": "2", "window": "5", "window_unit": "minutes", "per": "host"})
	if rule.Sentence != "When more than 2 log lines (severity error or worse) arrive in 5 minutes, per host." {
		t.Errorf("sentence %q", rule.Sentence)
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 7, h, m, 0, 0, time.UTC) }
	errs := func(when time.Time, n int) []logstore.LogLine {
		var out []logstore.LogLine
		for range n {
			out = append(out, logstore.LogLine{Time: when, Source: "j", Host: "pod1", Unit: "caddy.service", Severity: logstore.Error, Message: "boom `x`"})
		}
		return out
	}
	r.clock.Advance(at(9, 0).Sub(r.clock.Now()))
	r.add(t, errs(at(9, 1), 3)...)
	r.add(t, errs(at(9, 1), 2)...) // two at warning-or-worse level do not matter; these are errors too
	for m := 2; m <= 10; m++ {
		r.step(t, at(9, m).Add(20*time.Second))
	}
	if n := len(r.events(t)); n != 1 {
		t.Fatalf("%d events while over then dropping, want 1", n)
	}
	if b := r.events(t)[0].Body; !strings.Contains(b, "boom 'x'") {
		t.Errorf("backticks must not reach the message: %s", b)
	}
	// Inside the cooldown a new burst is recorded and held.
	r.add(t, errs(at(9, 30), 3)...)
	for m := 11; m <= 40; m++ {
		r.step(t, at(9, m).Add(20*time.Second))
	}
	eq(t, states(r.events(t)), []string{"A:pending", "A:suppressedcooldown"})
}

func TestLogRuleNeverMatchesFlowmonsOwnLogs(t *testing.T) {
	r := newLogRig(t)
	_, err := r.eng.CreateRule(context.Background(), RuleCreate{Template: TemplateLogMatch, Params: map[string]string{"filter": "source=flowmon"}})
	if err == nil || !strings.Contains(err.Error(), "Flowmon's own logs") {
		t.Errorf("source=flowmon: %v", err)
	}
	for _, bad := range []string{"from=2026-12-07T00:00:00Z", "trace=abc", "host=a&host=b", "regex=(", "severity=loud", "field=novalue"} {
		if _, _, err := parseLogFilter(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	// A per-source Rule never sees the flowmon source.
	rule := r.newRule(t, TemplateLogMatch, map[string]string{"count": "1", "window": "5", "window_unit": "minutes", "per": "source"})
	_ = rule
	at := time.Date(2026, 12, 7, 9, 1, 0, 0, time.UTC)
	r.clock.Advance(at.Add(-time.Minute).Sub(r.clock.Now()))
	r.add(t, failures(at, "198.51.100.7", 5, logstore.FlowmonSource)...)
	r.step(t, at.Add(2*time.Minute))
	if n := len(r.events(t)); n != 0 {
		t.Errorf("Flowmon's own lines fired %d events", n)
	}
}

func TestLogMessagesNeverGoToUsersWhoCannotReadLogs(t *testing.T) {
	ctx := context.Background()
	reader := Account{ID: "u-op", Username: "op", Email: "op@example.org", ReadsLogs: true}
	viewer := Account{ID: "u-vw", Username: "vw", Email: "vw@example.org"}
	r := newUserRig(t, reader, viewer)
	a, b := newSink(t, 200), newSink(t, 200)
	r.personalHook(t, reader.ID, "op hook", a)
	r.personalHook(t, viewer.ID, "vw hook", b)
	r.tell(t, string(TemplateAuthFailed), UserRecipient(reader.ID), UserRecipient(viewer.ID))
	err := r.eng.Emit(ctx, Event{Rule: string(TemplateAuthFailed), Kind: KindLogMatch, Subject: "198.51.100.7",
		Data: logMatchKind.Sample})
	if err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	if len(a.titles()) != 1 || len(b.titles()) != 0 {
		t.Errorf("reader got %q, viewer got %q", a.titles(), b.titles())
	}
	eq(t, states(r.events(t)), []string{"op via Webhook:sent", "vw:suppressed" + ReasonUserNoLogs})
}

// countingLogs counts what the detector reads from the Log Store.
type countingLogs struct {
	LogSource
	searches, counts int
}

func (c *countingLogs) Search(ctx context.Context, f logstore.Filter, p logstore.Cursor) (logstore.Page, error) {
	c.searches++
	return c.LogSource.Search(ctx, f, p)
}

func (c *countingLogs) CountBy(ctx context.Context, f logstore.Filter, by logstore.Group, b time.Duration) ([]logstore.GroupCount, error) {
	c.counts++
	return c.LogSource.CountBy(ctx, f, by, b)
}

// 400 values over the limit give at most maxLogFires Events and one summary, with a bounded
// number of reads of the Log Store.
func TestManyValuesOverTheLimitAreCappedAndSummed(t *testing.T) {
	r := newLogRig(t)
	enable(t, r.rig, string(TemplateAuthFailed))
	spy := &countingLogs{LogSource: r.logs.(LogSource)}
	r.det.Logs = spy
	at := func(m, s int) time.Time { return time.Date(2026, 12, 7, 9, m, s, 0, time.UTC) }
	r.clock.Advance(at(3, 0).Sub(r.clock.Now()))
	for i := range 400 {
		r.add(t, failures(at(7, 0), fmt.Sprintf("198.51.100.%d", i), 11, "otlp")...)
	}
	for m := 4; m <= 12; m++ {
		r.step(t, at(m, 20))
	}
	evs := r.events(t)
	if len(evs) != maxLogFires+1 {
		t.Fatalf("%d events, want %d and one summary", len(evs), maxLogFires)
	}
	summaries := 0
	for _, e := range evs {
		if strings.HasPrefix(e.Title, "and ") {
			summaries++
			if e.Title != "and 380 more remoteIp values over the limit" || e.Link == nil || !strings.Contains(e.Link.Path, "/logs?from=") {
				t.Errorf("summary %q link %+v", e.Title, e.Link)
			}
		}
	}
	if summaries != 1 {
		t.Errorf("%d summaries", summaries)
	}
	// One minute read per message; a minute holds 11 lines, so one page each.
	if spy.searches > maxLogFires*firstLinePages {
		t.Errorf("%d searches for %d messages", spy.searches, maxLogFires)
	}
	// Minutes after the first stay quiet: the values over the limit are remembered, not repeated.
	r.step(t, at(13, 20))
	if n := len(r.events(t)); n != maxLogFires+1 {
		t.Errorf("%d events after the next minute", n)
	}
}

func TestLogRulesNameDataSources(t *testing.T) {
	r := newLogRig(t)
	names := SourceNamer(func(id string) string {
		if id == "ds-1" {
			return "Stalwart"
		}
		return id
	})
	r.det.SourceName, r.eng.sourceName = names, names
	enable(t, r.rig, string(TemplateLogErrors))
	at := func(m, s int) time.Time { return time.Date(2026, 12, 7, 9, m, s, 0, time.UTC) }
	r.clock.Advance(at(3, 0).Sub(r.clock.Now()))
	var ls []logstore.LogLine
	for range 6 {
		ls = append(ls, logstore.LogLine{Time: at(7, 0), Source: "ds-1", Severity: logstore.Error, Message: "boom"},
			logstore.LogLine{Time: at(7, 0), Source: "ds-gone", Severity: logstore.Error, Message: "boom"})
	}
	r.add(t, ls...)
	for m := 4; m <= 9; m++ {
		r.step(t, at(m, 20))
	}
	got := map[string]string{}
	for _, e := range r.events(t) {
		got[e.Subject] = e.Title
	}
	if got["logs:ds-1"] != "Stalwart: 6 log lines matched in 5 minutes" || got["logs:ds-gone"] != "ds-gone: 6 log lines matched in 5 minutes" {
		t.Errorf("titles by subject: %v", got)
	}
	rule := r.newRule(t, TemplateLogMatch, map[string]string{"filter": "source=ds-1", "per": "none"})
	if rule.Sentence != "When more than 10 log lines (Data Source Stalwart) arrive in 5 minutes." {
		t.Errorf("sentence %q", rule.Sentence)
	}
	p, err := r.eng.PreviewRule(context.Background(), PreviewInput{Template: TemplateLogErrors})
	if err != nil || len(p.Fires) != 2 {
		t.Fatalf("preview %+v %v", p, err)
	}
	labels := []string{p.Fires[0].Subject, p.Fires[1].Subject}
	if !(strings.Contains(strings.Join(labels, ","), "Stalwart") && strings.Contains(strings.Join(labels, ","), "ds-gone")) {
		t.Errorf("preview labels %v", labels)
	}
}

// A Rule that counts all lines together has a subject of its own, so muting one mutes only it.
func TestPerNothingSubjectIsUniquePerRule(t *testing.T) {
	r := newLogRig(t)
	a := r.newRule(t, TemplateLogMatch, map[string]string{"filter": "severity=error", "count": "0"})
	b := r.newRule(t, TemplateLogMatch, map[string]string{"filter": "severity=error", "count": "0"})
	at := time.Date(2026, 12, 7, 9, 1, 0, 0, time.UTC)
	r.clock.Advance(at.Add(-time.Minute).Sub(r.clock.Now()))
	r.add(t, logstore.LogLine{Time: at, Source: "j", Severity: logstore.Error, Message: "x"})
	r.step(t, at.Add(2*time.Minute))
	subjects := map[string]bool{}
	for _, e := range r.events(t) {
		subjects[e.Subject] = true
	}
	if !subjects["logs:"+a.ID] || !subjects["logs:"+b.ID] || len(subjects) != 2 {
		t.Errorf("subjects %v", subjects)
	}
}

func TestLogRuleSettingsAreChecked(t *testing.T) {
	many := []string{}
	for i := range 20 {
		many = append(many, fmt.Sprintf("field=k%d%%3Dv", i))
	}
	for name, params := range map[string]map[string]string{
		"= in the name":        {"per": "field", "per_field": "a=b"},
		"& in the name":        {"per": "field", "per_field": "a&b"},
		"space in the name":    {"per": "field", "per_field": "a b"},
		"too many fields":      {"per": "field", "per_field": "remoteIp", "filter": strings.Join(many, "&")},
		"long name":            {"per": "field", "per_field": strings.Repeat("k", 101)},
		"window too long":      {"window": "25", "window_unit": "hours"},
		"unknown setting":      {"nope": "1"},
		"per without a source": {"per": "sender"},
	} {
		if _, _, err := parseLog(TemplateLogMatch, params); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// 19 filter fields and the per field make 20, which is allowed; a per field already in the filter adds none.
	if _, _, err := parseLog(TemplateLogMatch, map[string]string{"per": "field", "per_field": "x", "filter": strings.Join(many[:19], "&")}); err != nil {
		t.Errorf("20 fields: %v", err)
	}
	if _, _, err := parseLog(TemplateLogMatch, map[string]string{"per": "field", "per_field": "k0", "filter": strings.Join(many, "&")}); err != nil {
		t.Errorf("per field in the filter: %v", err)
	}
}

// A field with a different value on every line can't blow up a Preview: the Log Store picks the busiest.
func TestPreviewOfAUniqueValuePerLineIsBounded(t *testing.T) {
	r := newLogRig(t)
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	r.clock.Advance(now.Sub(r.clock.Now()))
	var ls []logstore.LogLine
	for i := range 5000 {
		ls = append(ls, logstore.LogLine{Time: now.Add(-time.Duration(i) * time.Minute), Source: "j", Message: "x", Fields: map[string]string{"id": fmt.Sprint(i)}})
	}
	// Two values that really are busy.
	ls = append(ls, failures(now.Add(-time.Hour), "198.51.100.7", 15, "otlp")...)
	r.add(t, ls...)
	p, err := r.eng.PreviewRule(context.Background(), PreviewInput{Template: TemplateLogMatch, Params: map[string]string{"filter": "", "count": "10", "per": "field", "per_field": "remoteIp"}})
	if err != nil || p.Sent != 1 || p.Fires[0].Subject != "198.51.100.7" {
		t.Errorf("remoteIp preview: %+v %v", p, err)
	}
	// Every id has one line: none is over the limit, and the answer comes back at once.
	p, err = r.eng.PreviewRule(context.Background(), PreviewInput{Template: TemplateLogMatch, Params: map[string]string{"count": "0", "per": "field", "per_field": "id"}})
	if err != nil || p.Sent+p.Held == 0 || len(p.Fires) > maxPreviewFires {
		t.Errorf("id preview: sent %d held %d fires %d %v", p.Sent, p.Held, len(p.Fires), err)
	}
	top, err := r.logs.TopBy(context.Background(), logstore.Filter{}, logstore.Group{Field: "id"}, 0, maxPreviewSubjects)
	if err != nil || len(top.Values) != maxPreviewSubjects || top.Total != 5000 {
		t.Errorf("the Log Store returned %d of %d values: %v", len(top.Values), top.Total, err)
	}
}

// Report Recipients who can't read logs get the Notifications section without log Rules' Events.
func TestReportsLeaveLogEventsOutForUsersWhoCannotReadLogs(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	day := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	for _, ru := range []flowstore.NotificationRule{
		{ID: "auth_failed", Template: "auth_failed", Params: "{}", Recipients: "[]", Enabled: true, Builtin: true, Created: day, Updated: day},
		{ID: "new_device", Template: "new_device", Params: "{}", Recipients: "[]", Enabled: true, Builtin: true, Created: day, Updated: day},
	} {
		if _, err := r.store.AddNotificationRule(ctx, ru); err != nil {
			t.Fatal(err)
		}
	}
	for i, k := range [][2]string{{"auth_failed", KindLogMatch}, {"new_device", KindNewDevice}} {
		if err := r.store.AddNotificationEvent(ctx, flowstore.NotificationEvent{ID: fmt.Sprint(i), At: day.Add(time.Hour), Rule: k[0], Kind: k[1], Subject: "s", Title: "t", Body: "b", Payload: "{}"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	d := reportDef{ID: "x", Name: "N", Schedule: Schedule{Frequency: Daily}, Sections: []Section{SectionNotifications}}
	p := Period{From: day, To: day.Add(24 * time.Hour)}
	all, err := r.rep.build(ctx, d, p, true)
	if err != nil {
		t.Fatal(err)
	}
	limited, err := r.rep.build(ctx, d, p, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all.Full, "Repeated sign-in failures") || strings.Contains(limited.Full, "Repeated sign-in failures") || !strings.Contains(limited.Full, "**New Device**: 1") {
		t.Errorf("with logs:\n%s\nwithout:\n%s", all.Full, limited.Full)
	}
}
