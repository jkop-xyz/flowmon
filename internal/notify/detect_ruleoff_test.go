package notify

import (
	"context"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/datasource"
)

func (r *rig) switchRule(t *testing.T, id TemplateID, on bool) {
	t.Helper()
	if _, err := r.eng.UpdateRule(context.Background(), string(id), RuleUpdate{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
}

func TestSwitchingTheSourceRuleOnReportsWhatIsFailing(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	src := datasource.Status{Source: datasource.Source{ID: "s1", Kind: "adguard", Name: "Home", Enabled: true}}
	d := &SourcesDetector{State: r.store, Emit: r.eng, Sources: func() []datasource.Status { return []datasource.Status{src} },
		KindTitle: func(string) string { return "AdGuard Home" }}
	check := func(by time.Duration) {
		t.Helper()
		r.clock.Advance(by)
		if err := d.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}
	fail := func() {
		src.Health = datasource.Health{State: datasource.StateFailing, Since: r.clock.Now(), Error: "connection refused"}
	}
	recover := func() { src.Health = datasource.Health{State: datasource.StateOK, Since: r.clock.Now()} }
	failing, healthy := `AdGuard Home source "Home" is failing`, `AdGuard Home source "Home" is healthy again`

	// Fails while the Rule is off: silent, then reported once when it is switched on.
	r.switchRule(t, TemplateSourceUnhealthy, false)
	fail()
	check(5 * time.Minute)
	check(time.Hour)
	eq(t, good.titles(), []string{})
	r.switchRule(t, TemplateSourceUnhealthy, true)
	check(time.Minute)
	check(time.Minute)
	eq(t, good.titles(), []string{failing})

	// The same failure isn't repeated after the Rule was off for a while.
	r.switchRule(t, TemplateSourceUnhealthy, false)
	check(time.Hour)
	r.switchRule(t, TemplateSourceUnhealthy, true)
	check(48 * time.Hour)
	eq(t, good.titles(), []string{failing})

	// It recovers and fails again while the Rule is off: another failure, so reported.
	r.switchRule(t, TemplateSourceUnhealthy, false)
	recover()
	check(time.Minute)
	fail()
	check(5 * time.Minute)
	r.switchRule(t, TemplateSourceUnhealthy, true)
	check(48 * time.Hour)
	eq(t, good.titles(), []string{failing, failing})
	recover()
	check(time.Minute)
	eq(t, good.titles(), []string{failing, failing, healthy})

	// One that came and went while the Rule was off is never mentioned.
	r.switchRule(t, TemplateSourceUnhealthy, false)
	fail()
	check(5 * time.Minute)
	r.switchRule(t, TemplateSourceUnhealthy, true)
	recover()
	check(time.Minute)
	eq(t, good.titles(), []string{failing, failing, healthy})
}

func TestSwitchingTheFlowsRuleOnReportsThatTheyAreStopped(t *testing.T) {
	ctx := context.Background()
	good := newSink(t, 200)
	r := newRig(t, "", good)
	last := r.clock.Now()
	st := collector.Status{Started: last, LastAccepted: &last, LastAcceptedFrom: "192.0.2.1",
		Exporters: []collector.ExporterStatus{{Address: "192.0.2.1", Approval: "approved"}}}
	d := &FlowsDetector{State: r.store, Emit: r.eng, Status: func() collector.Status { return st }, WarnAfter: 10 * time.Minute}
	check := func(by time.Duration) {
		t.Helper()
		r.clock.Advance(by)
		if err := d.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
		r.eng.Deliver(ctx)
	}
	arrive := func() {
		at := r.clock.Now()
		st.LastAccepted = &at
	}
	stopped, resumed := "Flows stopped arriving", "Flows are arriving again"

	r.switchRule(t, TemplateFlowsStopped, false)
	check(time.Hour)
	eq(t, good.titles(), []string{})
	r.switchRule(t, TemplateFlowsStopped, true)
	check(time.Minute)
	check(time.Minute)
	eq(t, good.titles(), []string{stopped})

	r.switchRule(t, TemplateFlowsStopped, false)
	check(time.Hour)
	r.switchRule(t, TemplateFlowsStopped, true)
	check(48 * time.Hour)
	eq(t, good.titles(), []string{stopped})

	r.switchRule(t, TemplateFlowsStopped, false)
	arrive()
	check(time.Minute)
	check(time.Hour)
	r.switchRule(t, TemplateFlowsStopped, true)
	check(48 * time.Hour)
	eq(t, good.titles(), []string{stopped, stopped})
	arrive()
	check(time.Minute)
	eq(t, good.titles(), []string{stopped, stopped, resumed})
}
