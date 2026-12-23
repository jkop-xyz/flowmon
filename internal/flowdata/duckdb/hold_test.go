package duckdb

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// Reprocess and a store move rewrite whole days, and ingest, SNMP and the state share the
// file's write lock with them. None of them may be kept waiting for long. FLOWMON_HOLD_FLOWS
// sets the size of the day; 400000 is what issue #358 was measured with.
func TestRewritingADayHoldsTheWriteLockBriefly(t *testing.T) {
	n := 40_000
	if v, err := strconv.Atoi(os.Getenv("FLOWMON_HOLD_FLOWS")); err == nil {
		n = v
	}
	s := open(t).engine
	day := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	exporter := netip.MustParseAddr("192.0.2.1")
	const batch = 5000
	for i := 0; i < n; i += batch {
		fs := make([]flow.Flow, batch)
		for j := range fs {
			k := i + j
			end := day.Add(time.Duration(k) * 86_000 * time.Millisecond / time.Duration(n/1000+1))
			fs[j] = flow.Flow{Exporter: exporter, Received: end, ExportTime: end, Start: end.Add(-time.Minute), End: end,
				Src: netip.AddrFrom4([4]byte{192, 168, 88, byte(k % 200)}), Dst: netip.AddrFrom4([4]byte{198, 51, 100, byte(k % 250)}),
				SrcPort: uint16(k), DstPort: uint16(k * 7919 % 30_000), Protocol: 6, Bytes: 1000, Packets: 2, Direction: flow.DirectionOutbound,
				Fields: make([]byte, 60)}
			fs[j].Local, fs[j].Peer, fs[j].PeerPort = fs[j].Src, fs[j].Dst, fs[j].DstPort
			fs[j].PeerCountry, fs[j].PeerASN = "NL", uint32(k%500+1)
		}
		must(t, s.Write(ctx, fs))
	}
	if _, err := s.BuildDomainRollups(ctx, day.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, day.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	must(t, s.Compact(ctx))

	// longest measures how long a caller that asks for the lock every millisecond waits.
	longest := func(what string, fn func()) time.Duration {
		var most atomic.Int64
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
				}
				start := time.Now()
				s.file.Lock()
				s.file.Unlock() //nolint:staticcheck // only the wait matters
				most.Store(max(most.Load(), int64(time.Since(start))))
				time.Sleep(time.Millisecond)
			}
		}()
		start := time.Now()
		fn()
		took := time.Since(start)
		close(stop)
		<-done
		t.Log(fmt.Sprintf("%s of %d Flows: took %v, longest wait for the write lock %v", what, n, took.Round(time.Millisecond), time.Duration(most.Load()).Round(time.Millisecond)))
		return time.Duration(most.Load())
	}
	const limit = 5 * time.Second
	if w := longest("reprocess", func() {
		_, _, err := flowdata.Reprocess(ctx, s, exporter, day, func(f *flow.Flow) { f.PeerCountry = "DE" }, nil, nil)
		must(t, err)
	}); w > limit {
		t.Errorf("a write waited %v for Reprocess", w)
	}
	for _, tb := range []flowdata.Table{flowdata.TableFlows, flowdata.TableRollupHour} {
		if w := longest("replacing "+string(tb), func() {
			var rows [][]flowdata.Row
			must(t, s.ExportDay(ctx, tb, day, func(b []flowdata.Row) error { rows = append(rows, b); return nil }))
			must(t, s.ReplaceDay(ctx, tb, day, func(yield func([]flowdata.Row) error) error {
				for _, b := range rows {
					if err := yield(b); err != nil {
						return err
					}
				}
				return nil
			}))
		}); w > limit {
			t.Errorf("a write waited %v for a store move", w)
		}
	}
	longest("compaction", func() { must(t, s.Compact(ctx)) })
	longest("Top Remote IPs", func() {
		_, err := s.BuildTopRemote(ctx, day.Add(48*time.Hour), time.Minute)
		must(t, err)
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
