package flowdatatest

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

var healthCases = []testCase{
	{"DeviceHealthSeriesAndLatest", testHealth},
	{"DeviceHealthAcrossMidnight", testHealthMidnight},
}

func poll(t *testing.T, s flowdata.Store, source string, when time.Time, m map[string]float64) {
	t.Helper()
	must(t, s.WriteHealth(ctx, series.Health{Source: source, At: when, Boot: when.Add(-time.Hour), Metrics: m}))
}

func testHealth(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	// Three polls in three minutes. cpu 10, 20, 30; load 1, 1, 2 (a mean that isn't a whole
	// number); temperature below zero; the second poll has no temperature, as a device may not offer a reading.
	poll(t, s, "ap", t0.Add(10*time.Second), map[string]float64{"cpu": 10, "load": 1, "temperature:ambient": -5.5})
	poll(t, s, "ap", t0.Add(70*time.Second), map[string]float64{"cpu": 20, "load": 1})
	poll(t, s, "ap", t0.Add(150*time.Second), map[string]float64{"cpu": 30, "load": 2, "temperature:ambient": -4.5})
	poll(t, s, "sw", t0.Add(20*time.Second), map[string]float64{"cpu": 7})

	pts, err := s.HealthSeries(ctx, "ap", t0, t0.Add(time.Hour))
	must(t, err)
	eq(t, "minutes", pts, []flowdata.HealthPoint{
		{T: t0, Metrics: map[string]float64{"cpu": 10, "load": 1, "temperature:ambient": -5.5}},
		{T: t0.Add(time.Minute), Metrics: map[string]float64{"cpu": 20, "load": 1}},
		{T: t0.Add(2 * time.Minute), Metrics: map[string]float64{"cpu": 30, "load": 2, "temperature:ambient": -4.5}},
	})
	// A day or more: one point per hour, each metric the mean of its readings: 60/3, 4/3 and -10/2.
	hours, err := s.HealthSeries(ctx, "ap", t0.Truncate(24*time.Hour), t0.Truncate(24*time.Hour).Add(48*time.Hour))
	must(t, err)
	if len(hours) != 1 || !hours[0].T.Equal(t0) || len(hours[0].Metrics) != 3 || !near(hours[0].Metrics["cpu"], 20) ||
		!near(hours[0].Metrics["load"], 4.0/3) || !near(hours[0].Metrics["temperature:ambient"], -5) {
		t.Errorf("hours %+v", hours)
	}
	other, err := s.HealthSeries(ctx, "sw", t0, t0.Add(time.Hour))
	must(t, err)
	eq(t, "another source", len(other), 1)
	none, err := s.HealthSeries(ctx, "ap", t0.Add(10*time.Hour), t0.Add(11*time.Hour))
	must(t, err)
	eq(t, "a quiet range", len(none), 0)

	latest, err := s.LatestHealth(ctx, "")
	must(t, err)
	eq(t, "sources", len(latest), 2)
	ap := latest["ap"]
	eq(t, "latest of ap", ap.Metrics, map[string]float64{"cpu": 30, "load": 2, "temperature:ambient": -4.5})
	if ap.At.Before(t0.Add(2*time.Minute)) || ap.At.After(t0.Add(150*time.Second)) {
		t.Errorf("latest of ap is from %v, want the third poll", ap.At)
	}
	if ap.Boot != nil {
		t.Errorf("Boot %v: when it booted is state, not Flow Data", ap.Boot)
	}
	one, err := s.LatestHealth(ctx, "sw")
	must(t, err)
	eq(t, "one source", [2]any{len(one), one["sw"].Metrics}, [2]any{1, map[string]float64{"cpu": 7}})
	nothing, err := s.LatestHealth(ctx, "nobody")
	must(t, err)
	eq(t, "unknown source", len(nothing), 0)
}

func testHealthMidnight(t *testing.T, newEngine NewEngine) {
	s := newEngine(t)
	poll(t, s, "ap", midnight.Add(-30*time.Second), map[string]float64{"cpu": 10})
	poll(t, s, "ap", midnight.Add(30*time.Second), map[string]float64{"cpu": 30})
	pts, err := s.HealthSeries(ctx, "ap", midnight.Add(-time.Hour), midnight.Add(time.Hour))
	must(t, err)
	eq(t, "minutes", pts, []flowdata.HealthPoint{
		{T: midnight.Add(-time.Minute), Metrics: map[string]float64{"cpu": 10}},
		{T: midnight, Metrics: map[string]float64{"cpu": 30}},
	})
	// By hours: 23:00 and 00:00 are different hours.
	hours, err := s.HealthSeries(ctx, "ap", midnight.Add(-24*time.Hour), midnight.Add(24*time.Hour))
	must(t, err)
	eq(t, "hours", hours, []flowdata.HealthPoint{
		{T: midnight.Add(-time.Hour), Metrics: map[string]float64{"cpu": 10}},
		{T: midnight, Metrics: map[string]float64{"cpu": 30}},
	})
}
