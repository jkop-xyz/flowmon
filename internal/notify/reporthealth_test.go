package notify

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/datasource"
)

// healthRig is the two problem detectors with their Engine, and Reports over the same store.
type healthRig struct {
	*rig
	t       *testing.T
	rep     *Reports
	sources []datasource.Status
	flows   collector.Status
	ds      []Detector
}

func newHealthRig(t *testing.T) *healthRig {
	h := &healthRig{rig: newRig(t, "", newSink(t, 200)), t: t}
	now := h.clock.Now()
	h.sources = []datasource.Status{{Source: datasource.Source{ID: "s1", Kind: "adguard", Name: "Home", Enabled: true}, Health: datasource.Health{State: datasource.StateOK, Since: now}}}
	h.flows = collector.Status{Started: now, LastAccepted: &now, LastAcceptedFrom: "192.0.2.1", Exporters: []collector.ExporterStatus{{Address: "192.0.2.1", Approval: "approved"}}}
	h.ds = []Detector{
		&SourcesDetector{State: h.store, Emit: h.eng, Sources: func() []datasource.Status { return h.sources }, KindTitle: func(string) string { return "AdGuard Home" }},
		&FlowsDetector{State: h.store, Emit: h.eng, Status: func() collector.Status { return h.flows }, WarnAfter: 10 * time.Minute},
	}
	h.rep = NewReports(ReportOptions{Store: h.store, Now: h.clock.Now, Location: time.UTC})
	return h
}

func (h *healthRig) source(s datasource.State) {
	h.sources[0].Health = datasource.Health{State: s, Since: h.clock.Now(), Error: "connection refused"}
}

// arrive makes a Flow arrive now.
func (h *healthRig) arrive() {
	now := h.clock.Now()
	h.flows.LastAccepted = &now
}

func (h *healthRig) after(d time.Duration) {
	h.t.Helper()
	h.clock.Advance(d)
	for _, det := range h.ds {
		if err := det.Check(context.Background(), h.clock.Now()); err != nil {
			h.t.Fatal(err)
		}
	}
}

// health is the Health section for the 24 hours that ended ago before now.
func (h *healthRig) health(ago time.Duration) string {
	h.t.Helper()
	to := h.clock.Now().Add(-ago)
	b, err := h.rep.build(context.Background(), reportDef{ID: "x", Name: "N", Schedule: Schedule{Frequency: Daily}, Sections: []Section{SectionHealth}},
		Period{From: to.Add(-24 * time.Hour), To: to}, true)
	if err != nil {
		h.t.Fatal(err)
	}
	return b.Full
}

const allWell = "No Exporter or Data Source was silent or failing."

func (h *healthRig) wants(what, got string, parts ...string) {
	h.t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			h.t.Errorf("%s: lacks %q:\n%s", what, p, got)
		}
	}
}

func TestAReportSaysWhatWasDownBeforeItsPeriod(t *testing.T) {
	h := newHealthRig(t) // 09:00 on Monday 7 December
	h.source(datasource.StateFailing)
	h.after(20 * time.Minute) // both reported at 09:20
	h.after(48 * time.Hour)
	both := []string{"**Data Source Home** for 2 days, from Mon 7 Dec 09:20, still the case at the end of the period",
		"**No Flows arrived from any Exporter** for 2 days, from Mon 7 Dec 09:20, still the case at the end of the period"}
	h.wants("two days later", h.health(0), both...)

	// They end after the period did, before the Report about it is written.
	h.source(datasource.StateOK)
	h.arrive()
	h.after(time.Hour)
	h.wants("ended since", h.health(time.Minute), both...)
	h.clock.Advance(time.Minute)
	h.wants("ended in the period", h.health(0), "**Data Source Home** for 2 days, from Mon 7 Dec 09:20.",
		"**No Flows arrived from any Exporter** for 2 days, from Mon 7 Dec 09:20.")

	h.clock.Advance(24 * time.Hour)
	h.wants("a day after", h.health(0), allWell)
}

func TestAReportKnowsAProblemOlderThanTheLog(t *testing.T) {
	h := newHealthRig(t)
	h.source(datasource.StateFailing)
	h.after(20 * time.Minute)
	h.eng.Deliver(context.Background())
	h.after(100 * 24 * time.Hour)
	if n, err := h.store.PruneNotificationEvents(context.Background(), h.clock.Now().Add(-Retention)); err != nil || n != 2 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	h.wants("still going on", h.health(0), "**A Data Source** for 100 days, from Mon 7 Dec 09:00, still the case",
		"**No Flows arrived from any Exporter** for 100 days, from Mon 7 Dec 09:00, still the case")
	h.source(datasource.StateOK)
	h.arrive()
	h.after(time.Minute)
	h.clock.Advance(time.Hour)
	h.wants("ended", h.health(0), "**Data Source Home** for 23 hours", "**No Flows arrived from any Exporter** for 23 hours")
}

// A detector forgets a problem without an Event when what it was about is gone.
func TestAReportForgetsProblemsWithoutARecovery(t *testing.T) {
	for name, end := range map[string]func(*healthRig){
		"switched off": func(h *healthRig) {
			h.sources[0].Enabled = false
			h.source(datasource.StateDisabled)
			h.flows.Exporters = nil
		},
		"deleted": func(h *healthRig) { h.sources, h.flows.Exporters = nil, nil },
		"ended with the Rules off": func(h *healthRig) {
			h.switchRule(h.t, TemplateSourceUnhealthy, false)
			h.switchRule(h.t, TemplateFlowsStopped, false)
			h.source(datasource.StateOK)
			h.arrive()
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHealthRig(t)
			h.source(datasource.StateFailing)
			h.after(20 * time.Minute)
			end(h)
			h.after(time.Hour)
			got := h.health(0)
			h.wants("the day it began", got, "**Data Source Home** from Mon 7 Dec 09:20. When it ended wasn't recorded",
				"**No Flows arrived from any Exporter** from Mon 7 Dec 09:20. When it ended wasn't recorded")
			if strings.Contains(got, "still the case") {
				t.Errorf("said to be still going on:\n%s", got)
			}
			h.clock.Advance(48 * time.Hour)
			h.wants("two days later", h.health(0), allWell)
		})
	}
}

// A Source switched off while failing, then on again and failing, failed twice.
func TestAReportDoesNotJoinTwoFailures(t *testing.T) {
	h := newHealthRig(t)
	h.source(datasource.StateFailing)
	h.after(20 * time.Minute)
	h.sources[0].Enabled = false
	h.source(datasource.StateDisabled)
	h.arrive()
	h.after(time.Minute)
	h.clock.Advance(48 * time.Hour)
	h.sources[0].Enabled = true
	h.source(datasource.StateFailing)
	h.arrive()
	h.after(5 * time.Minute)
	h.clock.Advance(time.Hour)
	h.wants("the day it failed again", h.health(0), "**Data Source Home** for 1 hour, from Wed 9 Dec 09:26, still the case")
	if got := h.health(0); strings.Contains(got, "7 Dec") {
		t.Errorf("the first failure is still in it:\n%s", got)
	}
}

// Flowmon 2.8.0 saved a problem as reported while its Rule was off.
func TestAnUpgradeForgetsProblemsThatWereNeverReported(t *testing.T) {
	ctx := context.Background()
	rules := []TemplateID{TemplateSourceUnhealthy, TemplateFlowsStopped}
	saved := func(h *healthRig) {
		since := h.clock.Now().Add(-3 * time.Hour)
		h.sources[0].Health = datasource.Health{State: datasource.StateFailing, Since: since, Error: "connection refused"}
		h.flows.Started, h.flows.LastAccepted = since, &since
		if err := h.store.SetNotificationState(ctx, map[string]string{"source:s1": "unhealthy:" + unixString(since), "flows": "stopped:" + unixString(since)}); err != nil {
			t.Fatal(err)
		}
		for _, id := range rules {
			off := false
			if _, err := h.eng.UpdateRule(ctx, string(id), RuleUpdate{Enabled: &off}); err != nil {
				t.Fatal(err)
			}
		}
	}
	on := func(h *healthRig) {
		for _, id := range rules {
			yes := true
			if _, err := h.eng.UpdateRule(ctx, string(id), RuleUpdate{Enabled: &yes}); err != nil {
				t.Fatal(err)
			}
		}
	}
	kinds := func(h *healthRig) []string {
		var out []string
		for _, e := range h.events(t) {
			out = append(out, e.Kind)
		}
		slices.Sort(out)
		return out
	}

	h := newHealthRig(t)
	saved(h)
	h.after(time.Minute)
	eq(t, kinds(h), nil)
	on(h)
	h.after(time.Minute)
	h.after(time.Minute)
	eq(t, kinds(h), []string{"stopped", "unhealthy"})
	h.arrive()
	h.source(datasource.StateOK)
	h.after(time.Minute)
	eq(t, kinds(h), []string{"recovered", "resumed", "stopped", "unhealthy"})

	// Over before the Rule was on: nothing was reported, so nothing recovers.
	h = newHealthRig(t)
	saved(h)
	on(h)
	h.arrive()
	h.source(datasource.StateOK)
	h.after(time.Minute)
	eq(t, kinds(h), nil)
}
