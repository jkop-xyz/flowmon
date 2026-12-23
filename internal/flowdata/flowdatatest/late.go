package flowdatatest

import (
	"fmt"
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
	{"TheDiskCapDropsNoMinutesWhileARawDayOnlyWaits", testLateCapMinutes},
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

// Yesterday's raw day, or its DNS Queries, would bring the Flow Data under the cap, and can't
// go yet. Minute Rollups are gone for good, so none may go in its place.
func testLateCapMinutes(t *testing.T, newEngine NewEngine) {
	day := t0.Truncate(24 * time.Hour)
	end := day.Add(24 * time.Hour)
	lateFor := ingest.New(ingest.Options{}).LateFor()
	for _, table := range []flowdata.Table{flowdata.TableFlows, flowdata.TableDNS} {
		t.Run(string(table), func(t *testing.T) {
			var flows []flow.Flow
			for d := range 5 {
				at := day.AddDate(0, 0, -d).Add(12 * time.Hour)
				for i := range 2000 {
					f := outbound(at.Add(time.Duration(i)*time.Second), at.Add(time.Duration(i)*time.Second), uint64(1000+i))
					f.SrcPort, f.LocalPort = uint16(1024+i), uint16(1024+i)
					f.Fields = []byte{byte(i), byte(i >> 8), byte(i * 31), 7, 1, 2, 3}
					flows = append(flows, f)
				}
			}
			s := loadBuilt(t, newEngine, flows...)
			if table == flowdata.TableDNS {
				for d := range 2 {
					var qs []flowdata.DNSQuery
					for i := range 5000 {
						qs = append(qs, query(day.AddDate(0, 0, -d).Add(time.Duration(i)*time.Second), "192.168.88.44", fmt.Sprintf("host-%d.example", i*7919), fmt.Sprintf("198.51.100.%d", i%250+1)))
					}
					must(t, s.WriteDNS(ctx, qs))
				}
			}
			must(t, s.Compact(ctx))
			_, err := s.BuildTopRemote(ctx, end.Add(lateFor), 37*time.Minute)
			must(t, err)
			for d := range 5 {
				if d == 0 && table == flowdata.TableFlows {
					continue // the day that waits
				}
				_, err := s.DropDay(ctx, flowdata.TableFlows, day.AddDate(0, 0, -d))
				must(t, err)
			}
			size, err := s.Size(ctx)
			must(t, err)

			var c flowdata.Cap
			// The day before is past waiting for: it goes, as ever.
			if table == flowdata.TableDNS {
				dropped, err := c.Enforce(ctx, s, size-1, end.Add(time.Hour), lateFor)
				must(t, err)
				eq(t, "dropped while an older day is left", dropped, []string{flowdata.PartitionName(table, day.AddDate(0, 0, -1))})
				size, err = s.Size(ctx)
				must(t, err)
			}
			for _, since := range []time.Duration{0, time.Hour, lateFor} {
				dropped, err := c.Enforce(ctx, s, size-1, end.Add(since), lateFor)
				must(t, err)
				eq(t, fmt.Sprintf("dropped %v after the day ended", since), len(dropped), 0)
				st := c.Status()
				eq(t, "over and waiting for a move", [2]bool{st.Over, st.Waiting}, [2]bool{true, false})
			}
			// The store was away: Flows wait for it, and the day waits longer.
			dropped, err := c.Enforce(ctx, s, size-1, end.Add(9*time.Hour), lateFor+8*time.Hour)
			must(t, err)
			eq(t, "dropped after an outage of 8 hours", len(dropped), 0)

			dropped, err = c.Enforce(ctx, s, size-1, end.Add(lateFor+time.Second), lateFor)
			must(t, err)
			eq(t, "dropped once no Flow can come", dropped, []string{flowdata.PartitionName(table, day)})
			eq(t, "over the cap then", c.Status().Over, false)
		})
	}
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
