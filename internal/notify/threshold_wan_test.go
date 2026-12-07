package notify

import (
	"context"
	"strings"
	"testing"
	"time"
)

// wanFake serves a line of the given speed whose download load is busy(minute of day).
func wanFake(line uint64, busy func(minute int) float64) WANReader {
	return func(_ context.Context, from, to time.Time) (*WANLoad, error) {
		w := &WANLoad{DownBps: line, UpBps: line}
		for t := from; t.Before(to); t = t.Add(time.Minute) {
			w.Points = append(w.Points, WANPoint{T: t, InBps: busy(t.Hour()*60 + t.Minute()), OutBps: 1e6})
		}
		return w, nil
	}
}

func TestLineBusyFiresOnceAndStaysQuietUntilItDrops(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	// 09:01 to 09:05 at 90 Mbit/s of a 100 Mbit/s line, 09:10 to 09:14 again, else 10.
	busy := func(m int) float64 {
		if (m >= 9*60+1 && m <= 9*60+5) || (m >= 9*60+10 && m <= 9*60+14) {
			return 90e6
		}
		return 10e6
	}
	r.eng.wan = wanFake(100e6, busy)
	on := true
	params := map[string]string{"percent": "80", "minutes": "3"}
	v, err := r.eng.UpdateRule(ctx, string(TemplateLineBusy), RuleUpdate{Enabled: &on, Params: &params})
	if err != nil || v.Sentence != "When the WAN load is above 80 % of line speed for 3 minutes." || v.Problem != "" {
		t.Fatalf("%v %+v", err, v)
	}
	d := r.detector()
	d.WAN = r.eng.wan
	at := func(m int) time.Time { return time.Date(2026, 12, 7, 9, m, 0, 0, time.UTC) }
	step := func(m int) {
		t.Helper()
		r.clock.Advance(at(m).Sub(r.clock.Now()))
		if err := d.Check(ctx, at(m)); err != nil {
			t.Fatal(err)
		}
	}
	step(3) // two busy minutes so far
	if n := len(r.events(t)); n != 0 {
		t.Fatalf("fired after 2 minutes: %d", n)
	}
	step(4) // 09:01 to 09:03 are busy
	step(5)
	step(6) // still busy: nothing more
	evs := r.events(t)
	if len(evs) != 1 || !strings.Contains(evs[0].Title, "The WAN was above 80 % of line speed for 3 minutes, at least 90 %") {
		t.Fatalf("events after the first surge: %+v", evs)
	}
	step(9)  // dropped under
	step(13) // busy again, inside the cooldown: recorded and held
	eq(t, states(r.events(t)), []string{"A:pending", "A:suppressedcooldown"})
}

func TestWANRulesRecordNothingWithoutAWANOrLineSpeed(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	on := true
	if _, err := r.eng.UpdateRule(ctx, string(TemplateLineBusy), RuleUpdate{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	problem := func() string {
		rules, _ := r.eng.Rules(ctx)
		for _, v := range rules {
			if v.ID == string(TemplateLineBusy) {
				return v.Problem
			}
		}
		return "missing"
	}
	if problem() != problemNoWAN {
		t.Errorf("no WAN: %q", problem())
	}
	d := r.detector()
	r.clock.Advance(20 * time.Minute)
	if err := d.Check(ctx, r.clock.Now()); err != nil || len(r.events(t)) != 0 {
		t.Fatalf("%v, %d events with no WAN", err, len(r.events(t)))
	}
	r.eng.wan = wanFake(0, func(int) float64 { return 90e6 })
	d.WAN = r.eng.wan
	if problem() != problemNoLine {
		t.Errorf("no line speed: %q", problem())
	}
	r.clock.Advance(time.Minute)
	if err := d.Check(ctx, r.clock.Now()); err != nil || len(r.events(t)) != 0 {
		t.Fatalf("%v, %d events with no line speed", err, len(r.events(t)))
	}
}

func TestSustainedRateOfTheWAN(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	r.eng.wan = wanFake(100e6, func(int) float64 { return 20e6 })
	rule := r.newRule(t, TemplateSustained, map[string]string{"subject": "wan", "rate": "10", "rate_unit": "Mbit/s", "minutes": "5"})
	if rule.Sentence != "When the WAN downloads faster than 10 Mbit/s for 5 minutes." {
		t.Errorf("sentence %q", rule.Sentence)
	}
	d := r.detector()
	d.WAN = r.eng.wan
	r.clock.Advance(10 * time.Minute)
	if err := d.Check(ctx, r.clock.Now()); err != nil {
		t.Fatal(err)
	}
	evs := r.events(t)
	if len(evs) != 1 || evs[0].Subject != "wan" || !strings.Contains(evs[0].Title, "The WAN kept downloading above 10 Mbit/s for 5 minutes, at least 20 Mbit/s") {
		t.Fatalf("%+v", evs)
	}
	p, err := r.eng.PreviewRule(ctx, PreviewInput{Template: TemplateSustained, Params: map[string]string{"subject": "wan", "rate": "10", "minutes": "5"}})
	if err != nil || p.Sent != 1 {
		t.Errorf("preview %+v %v", p, err)
	}
	if _, err := r.eng.CreateRule(ctx, RuleCreate{Template: TemplateLineBusy}); err == nil {
		t.Error("made a second Line busy Rule")
	}
}
