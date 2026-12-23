package flowdatatest

import (
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/ingest"
)

// A day that was dropped must not come back with one late Flow in it: charts would read
// that Flow for the whole day, and Reprocess would rebuild the day's Rollups from it.
var lateCases = []testCase{
	{"TheDiskCapKeepsADayALateFlowCanStillReach", testLateCap},
	{"RetentionKeepsADayAWaitingFlowCanStillReach", testLateRetention},
}

func testLateCap(t *testing.T, newEngine NewEngine) {
	const bytes = 1_200_000
	day := t0.Truncate(24 * time.Hour)
	end := day.Add(24 * time.Hour)
	s := loadBuilt(t, newEngine, outbound(t0, t0.Add(time.Hour), bytes), outbound(end.Add(10*time.Minute), end.Add(20*time.Minute), 1000))
	lateFor := ingest.New(ingest.Options{}).LateFor()
	hour := func(what string) {
		t.Helper()
		b, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0, To: t0.Add(time.Hour)})
		must(t, err)
		var sum float64
		for _, p := range b.Points {
			sum += p.OutboundBps * b.StepS / 8
		}
		if !near(sum, bytes) {
			t.Errorf("%s: the chart shows %.0f bytes from %s, want %d", what, sum, b.Source, bytes)
		}
	}

	// An hour after midnight every Watermark has passed, and ingest still takes the day's Flows.
	var c flowdata.Cap
	dropped, err := c.Enforce(ctx, s, 1, end.Add(time.Hour), lateFor)
	must(t, err)
	if slices.Contains(dropped, flowdata.PartitionName(flowdata.TableFlows, day)) || !c.Status().Over {
		t.Errorf("dropped %v, over %v; want the raw day kept and the cap reported as not met", dropped, c.Status().Over)
	}
	must(t, s.Write(ctx, []flow.Flow{outbound(end.Add(-10*time.Minute), end.Add(-9*time.Minute), 500)}))
	hour("after a late Flow")
	router := flowdata.NewRouter(&flowdata.Side{Store: s}, nil)
	_, _, err = flowdata.Reprocess(ctx, router, exporter, day, func(*flow.Flow) {}, nil, nil)
	must(t, err)
	total := top(t, s, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: day, To: end}).TotalBytes
	if !near(total, bytes+500) {
		t.Errorf("the day's Rollups count %.0f bytes after Reprocess, want %d", total, bytes+500)
	}
	hour("after Reprocess")

	// Once no Flow can come any more, the day goes.
	dropped, err = c.Enforce(ctx, s, 1, end.Add(lateFor+time.Second), lateFor)
	must(t, err)
	if !slices.Contains(dropped, flowdata.PartitionName(flowdata.TableFlows, day)) {
		t.Errorf("dropped %v, want the raw day too", dropped)
	}
	hour("from the Rollups")
}

func testLateRetention(t *testing.T, newEngine NewEngine) {
	day := t0.Truncate(24 * time.Hour)
	end := day.Add(24 * time.Hour)
	s := loadBuilt(t, newEngine, outbound(t0, t0.Add(time.Hour), 1000), outbound(end.Add(47*time.Hour), end.Add(48*time.Hour), 1000))
	// Two days of Flows wait for the store, and everything is kept for one.
	const waited = 48 * time.Hour
	lateFor := waited + ingest.New(ingest.Options{}).LateFor()
	r := flowdata.Retention{Raw: 24 * time.Hour, Minute: 24 * time.Hour, Hour: 24 * time.Hour, DNS: 24 * time.Hour}
	dropped, err := flowdata.ApplyRetention(ctx, s, r, end.Add(waited), lateFor)
	must(t, err)
	eq(t, "dropped while Flows wait", len(dropped), 0)
	// A Flow that ends just after midnight still counts in minutes of the day before.
	dropped, err = flowdata.ApplyRetention(ctx, s, r, end.Add(lateFor+time.Hour), lateFor)
	must(t, err)
	eq(t, "dropped once no Flow can end on the day", dropped, []string{flowdata.PartitionName(flowdata.TableFlows, day)})
	dropped, err = flowdata.ApplyRetention(ctx, s, r, end.Add(lateFor+7*time.Hour), lateFor)
	must(t, err)
	eq(t, "dropped once no Flow can count in it", slices.Contains(dropped, flowdata.PartitionName(flowdata.TableRollupMinute, day)), true)
}
