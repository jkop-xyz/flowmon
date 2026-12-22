package duckdb

import (
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// A store move replaces every Table of a day at once. The hour and the day lists of Top
// Remote IPs are in one table, and each keeps its own rows.
func TestBothTopRemoteListsAreReplacedAtOnce(t *testing.T) {
	s := open(t).engine
	day := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	const batch = 10_000
	counts := map[flowdata.Table]int{flowdata.TableTopRemoteHour: 4 * batch, flowdata.TableTopRemoteDay: 5 * batch}
	var staged sync.WaitGroup // until both have rows in a staging table
	staged.Add(len(counts))
	errs := make(chan error, len(counts))
	for tb, n := range counts {
		gran := "hour"
		if tb == flowdata.TableTopRemoteDay {
			gran = "day"
		}
		go func() {
			errs <- s.ReplaceDay(ctx, tb, day, func(yield func([]flowdata.Row) error) error {
				for from := 0; from < n; from += batch {
					rows := make([]flowdata.Row, batch)
					for i := range rows {
						local := netip.AddrFrom4([4]byte{192, 168, byte((from + i) / 250), byte((from + i) % 250)})
						rows[i] = flowdata.Row{gran, day, "192.0.2.1", local.String(), false, "198.51.100.1", "NL",
							uint32(64496), 1.0, 1.0, 1.0, 1.0, uint64(1), 0.0, 0.0}
					}
					if err := yield(rows); err != nil {
						return err
					}
					if from == 2*batch {
						staged.Done()
						staged.Wait()
					}
				}
				return nil
			})
		}()
	}
	for range counts {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	for tb, want := range counts {
		if n, err := s.CountDay(ctx, tb, day); err != nil || n != int64(want) {
			t.Errorf("%s has %d rows (%v), want %d", tb, n, err, want)
		}
	}
}
