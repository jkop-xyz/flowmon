package duckdb

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// A try that fails after its rows were appended leaves none of them, so the next one
// doesn't store them twice.
func TestAWriteThatFailedIsMadeAgain(t *testing.T) {
	old := flowdata.RetryWait
	flowdata.RetryWait = time.Millisecond
	t.Cleanup(func() { flowdata.RetryWait = old })
	s := open(t).engine
	end := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	f := flow.Flow{Exporter: netip.MustParseAddr("192.0.2.1"), Received: end, ExportTime: end, Start: end, End: end,
		Src: netip.MustParseAddr("192.168.88.2"), Dst: netip.MustParseAddr("198.51.100.2"), Bytes: 100, Packets: 1, Direction: flow.DirectionOutbound}
	f.Local, f.Peer = f.Src, f.Dst
	counts := func() (n [3]int64) {
		for i, tb := range []flowdata.Table{flowdata.TableFlows, flowdata.TableRollupMinute, flowdata.TableRollupHour} {
			c, err := s.CountDay(ctx, tb, end)
			must(t, err)
			n[i] = c
		}
		return n
	}

	left := 3
	s.beforeCommit = func() error {
		if left--; left >= 0 {
			return context.DeadlineExceeded
		}
		return nil
	}
	must(t, s.Write(ctx, []flow.Flow{f}))
	if got := counts(); got != [3]int64{1, 1, 1} {
		t.Errorf("%v rows of Flows, minute and hour Rollups after 3 failed tries, want one each", got)
	}

	refused := errors.New("refused")
	s.beforeCommit = func() error { return refused }
	if err := s.Write(ctx, []flow.Flow{f}); !errors.Is(err, refused) {
		t.Errorf("a refused write: %v", err)
	}
	if got := counts(); got != [3]int64{1, 1, 1} {
		t.Errorf("%v rows after a refused write, want none added", got)
	}
}
