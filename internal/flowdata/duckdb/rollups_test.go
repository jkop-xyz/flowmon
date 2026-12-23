package duckdb

import (
	"math"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

func (s *Store) rollupSum(t *testing.T, table, col string) (float64, int) {
	t.Helper()
	var sum float64
	var rows int
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(sum(`+col+`), 0), count(*) FROM `+table).Scan(&sum, &rows); err != nil {
		t.Fatal(err)
	}
	return sum, rows
}

func TestRollupsAreWrittenWithRawFlows(t *testing.T) {
	s := open(t)
	if err := s.Write(ctx, []flow.Flow{
		mkFlow(flow.DirectionOutbound, t0, t0.Add(2*time.Minute), 1200),
		mkFlow(flow.DirectionInbound, t0, t0, 500),
		mkFlow(flow.DirectionTransit, t0, t0, 9999),
	}); err != nil {
		t.Fatal(err)
	}
	tx, _ := s.rollupSum(t, "rollup_minute_20261118", "bytes_tx")
	rx, _ := s.rollupSum(t, "rollup_minute_20261118", "bytes_rx")
	htx, _ := s.rollupSum(t, "rollup_hour_202611", "bytes_tx")
	if math.Abs(tx-1200) > 1e-6 || rx != 500 || math.Abs(htx-1200) > 1e-6 {
		t.Errorf("minute tx %v rx %v, hour tx %v (transit must not count)", tx, rx, htx)
	}
}

func TestCompactionMergesPartialRowsAndKeepsTotals(t *testing.T) {
	s := open(t)
	for i := 0; i < 5; i++ { // five write batches touching the same keys
		if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0, 100)}); err != nil {
			t.Fatal(err)
		}
	}
	before, rowsBefore := s.rollupSum(t, "rollup_minute_20261118", "bytes_tx")
	if err := s.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	after, rowsAfter := s.rollupSum(t, "rollup_minute_20261118", "bytes_tx")
	if rowsBefore != 5 || rowsAfter != 1 || before != after || after != 500 {
		t.Errorf("rows %d → %d, sum %v → %v", rowsBefore, rowsAfter, before, after)
	}
	var flows uint64
	if err := s.db.QueryRowContext(ctx, `SELECT flows FROM rollup_minute_20261118`).Scan(&flows); err != nil || flows != 5 {
		t.Errorf("flows %d %v", flows, err)
	}
	// Late Flows for the same minute are added after compaction too.
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0, 100)}); err != nil {
		t.Fatal(err)
	}
	if sum, _ := s.rollupSum(t, "rollup_minute_20261118", "bytes_tx"); sum != 600 {
		t.Errorf("after a late Flow: %v", sum)
	}
}

func TestRetentionDropsWholeTables(t *testing.T) {
	s := open(t)
	old := t0.Add(-10 * 24 * time.Hour)
	if err := s.Write(ctx, []flow.Flow{
		mkFlow(flow.DirectionOutbound, old, old, 100),
		mkFlow(flow.DirectionOutbound, t0, t0, 100),
	}); err != nil {
		t.Fatal(err)
	}
	dropped, err := s.ApplyRetention(ctx, flowdata.DefaultRetention(), t0, 37*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 1 || dropped[0] != "flows_20261108" {
		t.Errorf("dropped %v; only the 10-day-old raw table should go", dropped)
	}
	// Its Rollups stay, so history survives.
	if res, _ := s.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: old.Add(-time.Hour), To: old.Add(time.Hour)}); len(res.Items) != 1 {
		t.Errorf("Rollups of the dropped day: %+v", res)
	}

	short := flowdata.Retention{Raw: time.Hour, Minute: time.Hour, Hour: 24 * time.Hour}
	dropped, err = s.ApplyRetention(ctx, short, t0.Add(60*24*time.Hour), 37*time.Minute)
	if err != nil || len(dropped) != 4 {
		t.Errorf("dropped %v %v", dropped, err)
	}
	if got := s.rollupTablesFor(flowdata.Minute, old, t0.Add(time.Hour)); len(got) != 0 {
		t.Errorf("left %v", got)
	}
}

func TestRetentionKeepsTheDayUntilTheWatermarkPassed(t *testing.T) {
	s := open(t)
	day := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, day, day, 1)}); err != nil {
		t.Fatal(err)
	}
	r := flowdata.Retention{Raw: time.Minute, Minute: 365 * 24 * time.Hour, Hour: 365 * 24 * time.Hour}
	justAfter := time.Date(2026, 11, 11, 0, 10, 0, 0, time.UTC)
	if dropped, _ := s.ApplyRetention(ctx, r, justAfter, 37*time.Minute); len(dropped) != 0 {
		t.Errorf("dropped %v while late Flows could still arrive", dropped)
	}
	if dropped, _ := s.ApplyRetention(ctx, r, justAfter.Add(time.Hour), 37*time.Minute); len(dropped) != 1 {
		t.Errorf("dropped %v after the Watermark passed", dropped)
	}
}

func TestReprocessReclassifiesOneExporter(t *testing.T) {
	s := open(t)
	other := mkFlow(flow.DirectionOutbound, t0, t0, 700)
	other.Exporter = netip.MustParseAddr("10.9.9.9")
	mine := mkFlow(flow.DirectionTransit, t0.Add(-25*time.Hour), t0.Add(-25*time.Hour), 1000) // the day before
	mine2 := mkFlow(flow.DirectionTransit, t0, t0, 2000)
	if err := s.Write(ctx, []flow.Flow{other, mine, mine2}); err != nil {
		t.Fatal(err)
	}
	hostTotal := func(from time.Time) float64 {
		res, err := s.Top(ctx, flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: from, To: t0.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return res.TotalBytes
	}
	if got := hostTotal(t0.Add(-time.Hour)); got != 700 {
		t.Fatalf("before: %v (transit Flows aren't in Rollups)", got)
	}

	// Reprocess from today: the classifier now says these Flows are outbound.
	n, window, err := s.Reprocess(ctx, exporter, t0, func(f *flow.Flow) { f.Direction = flow.DirectionOutbound }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || !window.Equal(t0.Truncate(24*time.Hour)) {
		t.Errorf("rewrote %d flows, window %v; only today's Flow of this Exporter", n, window)
	}
	if got := hostTotal(t0.Add(-time.Hour)); got != 2700 {
		t.Errorf("after: %v, want 700 (other Exporter, untouched) + 2000", got)
	}
	if got := hostTotal(t0.Add(-26 * time.Hour)); got != 2700 {
		t.Errorf("yesterday is outside the window and stays as it was: %v", got)
	}

	// Reprocessing again gives the same totals: Rollups were rebuilt, not added to.
	if _, _, err := s.Reprocess(ctx, exporter, t0, func(f *flow.Flow) { f.Direction = flow.DirectionOutbound }, nil); err != nil {
		t.Fatal(err)
	}
	_ = s.Compact(ctx)
	if got := hostTotal(t0.Add(-time.Hour)); got != 2700 {
		t.Errorf("reprocessing twice: %v", got)
	}
	// And the raw rows themselves were rewritten.
	var dir uint8
	if err := s.db.QueryRowContext(ctx, `SELECT direction FROM flows_20261118 WHERE exporter = ?`, exporter.String()).Scan(&dir); err != nil || flow.Direction(dir) != flow.DirectionOutbound {
		t.Errorf("raw direction %v %v", dir, err)
	}
}

// Retention drops days while the store mover or a reprocess compacts. The drop waits for one
// table, not for all of them, and a table that is gone is nobody's work any more.
func TestCompactWhileADayIsDropped(t *testing.T) {
	s := open(t)
	const days = 20
	day := func(i int) time.Time { return t0.AddDate(0, 0, i-days) }
	for range 3 {
		for i := range days {
			if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, day(i), day(i), 100)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	compacted := make(chan error, 1)
	// Both wait for the write lock, so the drop comes while Compact has most tables to do.
	s.file.Lock()
	dropped := make(chan error, 1)
	go func() {
		_, err := s.DropDay(ctx, flowdata.TableRollupMinute, day(days-2))
		dropped <- err
	}()
	go func() { compacted <- s.Compact(ctx) }()
	s.file.Unlock()
	if err := <-dropped; err != nil {
		t.Fatal(err)
	}
	if err := <-compacted; err != nil {
		t.Errorf("Compact while a day was dropped: %v", err)
	}
	if err := s.Compact(ctx); err != nil {
		t.Errorf("the next Compact: %v", err)
	}
	if n, err := s.CountDay(ctx, flowdata.TableRollupMinute, day(days-1)); err != nil || n != 1 {
		t.Errorf("the day after the dropped one has %d rows for one key (%v)", n, err)
	}
}
