package duckdb

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// A prune drops the days its preview names, of the kinds asked for and no others.
func TestPruneDropsWhatItsPreviewNames(t *testing.T) {
	s := open(t)
	for _, ago := range []int{60, 10, 9, 1, 0} {
		at := t0.AddDate(0, 0, -ago)
		if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, at, at, 100)}); err != nil {
			t.Fatal(err)
		}
	}
	p := flowdata.NewPruner(ctx, s.engine, func() time.Duration { return 37 * time.Minute })
	days := func(tb flowdata.Table) []time.Time {
		t.Helper()
		d, err := s.Days(ctx, tb)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	week := 7 * 24 * time.Hour
	for _, r := range []flowdata.Retention{{Raw: week}, {Raw: week, Minute: week, Hour: week}} {
		before := map[flowdata.Table][]time.Time{}
		for _, tb := range []flowdata.Table{flowdata.TableFlows, flowdata.TableRollupMinute, flowdata.TableRollupHour} {
			before[tb] = days(tb)
		}
		preview, err := p.Preview(ctx, r, t0)
		if err != nil {
			t.Fatal(err)
		}
		result, err := p.Prune(r, t0)
		if err != nil {
			t.Fatal(err)
		}
		if res := <-result; res.Err != nil || len(res.Dropped) == 0 {
			t.Fatalf("dropped %v (%v)", res.Dropped, res.Err)
		}
		for tb, had := range before {
			want := slices.DeleteFunc(had, func(d time.Time) bool { return slices.ContainsFunc(preview[tb], d.Equal) })
			if got := days(tb); !slices.EqualFunc(got, want, time.Time.Equal) {
				t.Errorf("%+v: %s has %v left, want %v", r, tb, got, want)
			}
		}
	}
	if raw := days(flowdata.TableFlows); len(raw) != 2 {
		t.Errorf("raw days left: %v, want yesterday's and today's", raw)
	}
	// t0 is in November, so only September's hour Rollups are a whole month past a week.
	if hour := days(flowdata.TableRollupHour); len(hour) != 30 {
		t.Errorf("%d days of hour Rollups left, want the month of t0", len(hour))
	}
}

// A Reprocess that found a day's raw Flows gone would write its Rollups anew from none.
func TestPruneAndReprocessKeepApart(t *testing.T) {
	s := open(t)
	old := t0.AddDate(0, 0, -10)
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, old, old, 100), mkFlow(flow.DirectionOutbound, t0, t0, 100)}); err != nil {
		t.Fatal(err)
	}
	reprocessing := true
	p := flowdata.NewPruner(ctx, s.engine, func() time.Duration { return 37 * time.Minute })
	p.Hold = func() bool {
		if !p.Running() {
			t.Error("a Reprocess that starts now wouldn't see the prune")
		}
		return reprocessing
	}
	r := flowdata.Retention{Raw: 24 * time.Hour}
	if _, err := p.Prune(r, t0); !errors.Is(err, flowdata.ErrReprocessing) || p.Running() {
		t.Errorf("during a Reprocess: %v, running %v", err, p.Running())
	}
	if days, _ := s.Days(ctx, flowdata.TableFlows); len(days) != 2 {
		t.Errorf("raw days left: %v", days)
	}
	reprocessing = false
	result, err := p.Prune(r, t0)
	if err != nil {
		t.Fatal(err)
	}
	if res := <-result; res.Err != nil || len(res.Dropped) != 1 {
		t.Errorf("after it: %+v", res)
	}
}
