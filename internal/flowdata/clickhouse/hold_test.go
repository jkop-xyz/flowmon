package clickhouse

import (
	"context"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// The final check of a move holds every write. When it is slow the writes go on after
// storemove.HoldLimit, and the move ends once the check fits.
func TestASlowFinalCheckLetsWritesGoOn(t *testing.T) {
	old := storemove.HoldLimit
	storemove.HoldLimit = time.Second
	t.Cleanup(func() { storemove.HoldLimit = old })
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	s := open(t, v)
	yesterday := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	if err := s.Write(ctx, revFlows(0, yesterday.Add(time.Hour), 10)); err != nil {
		t.Fatal(err)
	}
	router := flowdata.NewRouter(&flowdata.Side{Store: s}, nil)
	duck := revDuck(t, "back.duckdb")
	mover := storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: router, Opener: func(context.Context, string) (*flowdata.Side, error) { return &flowdata.Side{Store: duck}, nil }},
		Ledger:  &revLedger{st: storemove.State{Store: "flows", Active: "ch"}}, Label: "Flow Store", Retry: 50 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := mover.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mover.Close)
	// Slower than HoldLimit, so a check of yesterday, which is written to all the time, never fits.
	proxy.Slow("SELECT toFloat64(sum(", 1500*time.Millisecond)
	if err := mover.Start(ctx, storemove.Builtin); err != nil {
		t.Fatal(err)
	}
	n, slowest := 0, time.Duration(0)
	// The mover needs a while to get to its final check. Then the writes must go on.
	var held time.Time
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end) && (held.IsZero() || time.Since(held) < 5*time.Second); time.Sleep(50 * time.Millisecond) {
		n++
		began := time.Now()
		if err := router.Write(ctx, revFlows(n*100, yesterday.Add(2*time.Hour), 1)); err != nil {
			t.Fatal(err)
		}
		slowest = max(slowest, time.Since(began))
		if held.IsZero() && slowest >= 500*time.Millisecond {
			held = time.Now()
		}
	}
	if slowest < 500*time.Millisecond || slowest > 3*time.Second {
		t.Errorf("the slowest write took %s: held for up to a second or two is what the final check may do", slowest)
	}
	if st := mover.Status(); st.Phase != storemove.Moving {
		t.Fatalf("moved although the check never fit: %+v", st)
	}
	proxy.Slow("", 0)
	for end := time.Now().Add(30 * time.Second); mover.Status().Phase != storemove.Switched; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("still not moved: %+v", mover.Status())
		}
	}
	if got, err := duck.CountDay(ctx, flowdata.TableFlows, yesterday); err != nil || got != int64(10+n) {
		t.Errorf("%d Flows after the move, want %d: %v", got, 10+n, err)
	}
}
