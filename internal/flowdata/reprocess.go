package flowdata

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// ReprocessStore is what Reprocess needs of a Store.
type ReprocessStore interface {
	Days
	// RewriteDay passes day of t through rw and swaps the result in, in one step, while
	// writes to the day go on: nothing written meanwhile is lost, and none of it waits for
	// longer than the short steps at the start and the end.
	RewriteDay(ctx context.Context, t Table, day time.Time, rw Rewrite) error
	// Follow calls see with the Flows of every Write that lands, until stop is called. No
	// RewriteDay begins or swaps between the write and the call, so a Flow is either seen
	// by a RewriteDay of its day or passed to see after it. see must be quick and must not
	// call the store.
	Follow(see func(flows []flow.Flow)) (stop func())
	// RebuildDomainRollups counts exporter's Domain Rollups again from the Flows from
	// window on, after Reprocess rewrote them. It reads how far Domain Rollups are built
	// itself, atomically with the recount, because the builder moves that every minute.
	RebuildDomainRollups(ctx context.Context, exporter netip.Addr, window time.Time) error
}

// Rewrite says what RewriteDay makes of a day.
type Rewrite struct {
	// Rows gives the rows that take the place of batch, for the rows the day has when the
	// rewrite begins. It may change batch.
	Rows func(batch []Row) ([]Row, error)
	// Arrived does the same for rows written since. Writes may be waiting while it runs, so
	// it must be quick and must not call the store.
	Arrived func(batch []Row) []Row
	// Add, if set, gives rows to add to the day. It is called twice, the second time (last)
	// right before the swap with writes waiting, so it should give most of its rows the
	// first time. Arrived's conditions hold for it too.
	Add func(last bool) []Row
}

// Reprocess re-classifies one Exporter's raw Flows from the start of from's UTC day (or
// the oldest raw day, if later) and rebuilds that Exporter's Rollups and Domain Rollups
// from there, using the day operations. Rollups before the window, and other
// Exporters' data, are left as they were. Ingest goes on meanwhile, and what it writes is
// kept. progress, if set, is called after each day. observe, if set, sees the Exporter's
// reclassified Flows, for state that follows them such as Device addresses.
// It returns the number of Flows rewritten and the start of the window. When it fails part
// way, running it again puts the Exporter's Rollups right.
//
// The Exporter's Rollups from the window on are counted again from its Flows, each once:
// when its raw day is rewritten, or, if it is written after that, as it is written. Once a
// day of Rollups is swapped in, writes to it count by themselves.
func Reprocess(ctx context.Context, st ReprocessStore, exporter netip.Addr, from time.Time, classify func(*flow.Flow),
	progress func(day time.Time, flows int), observe func(ctx context.Context, flows []flow.Flow) error) (int, time.Time, error) {
	// What is written from here on is looked at again below, once it is known which days
	// are rewritten.
	var mu sync.Mutex
	var ahead map[time.Time]bool // the raw days not rewritten yet, whose Flows are counted when they are
	var early []flow.Flow        // the Exporter's Flows written before ahead was known
	var count func(flows []flow.Flow)
	stop := st.Follow(func(flows []flow.Flow) {
		mu.Lock()
		defer mu.Unlock()
		var mine []flow.Flow
		for i := range flows {
			if flows[i].Exporter == exporter && !ahead[flowDay(&flows[i])] {
				mine = append(mine, flows[i])
			}
		}
		if ahead == nil {
			early = append(early, mine...)
		} else if len(mine) > 0 {
			count(mine)
		}
	})
	defer stop()
	all, err := st.Days(ctx, TableFlows)
	if err != nil {
		return 0, time.Time{}, err
	}
	var days []time.Time
	for _, d := range all {
		if d.Add(24 * time.Hour).After(from) {
			days = append(days, d)
		}
	}
	if len(days) == 0 {
		return 0, time.Time{}, nil
	}
	window := from.UTC().Truncate(24 * time.Hour)
	if days[0].After(window) {
		window = days[0]
	}
	targets := []struct {
		t   Table
		acc *RollupAcc
	}{{TableRollupMinute, NewRollupAcc(Minute, window)}, {TableRollupHour, NewRollupAcc(Hour, window)}}
	mu.Lock()
	count = func(flows []flow.Flow) {
		for _, tg := range targets {
			tg.acc.Add(flows)
		}
	}
	ahead = map[time.Time]bool{}
	for _, d := range days {
		ahead[d] = true
	}
	count(slices.DeleteFunc(early, func(f flow.Flow) bool { return ahead[flowDay(&f)] }))
	early = nil
	mu.Unlock()

	// rebuild makes day of a Rollup table its other Exporters' rows plus the ones counted.
	rebuild := func(t Table, acc *RollupAcc, day time.Time) error {
		others := func(batch []Row) []Row {
			return slices.DeleteFunc(batch, func(r Row) bool { return str(r[1]) == exporter.String() })
		}
		err := st.RewriteDay(ctx, t, day, Rewrite{
			Rows:    func(batch []Row) ([]Row, error) { return others(batch), nil },
			Arrived: others,
			Add:     func(last bool) []Row { return acc.Take(day, last) },
		})
		if err != nil {
			return fmt.Errorf("rewriting %s: %w", PartitionName(t, day), err)
		}
		return nil
	}

	total := 0
	for _, day := range days {
		n := 0
		mine := func(batch []Row) []flow.Flow {
			var out []flow.Flow
			for i, r := range batch {
				if str(r[0]) != exporter.String() {
					continue
				}
				f := FlowFromRow(r)
				classify(&f)
				batch[i] = FlowRow(&f)
				out = append(out, f)
			}
			n += len(out)
			count(out)
			return out
		}
		err := st.RewriteDay(ctx, TableFlows, day, Rewrite{
			Rows: func(batch []Row) ([]Row, error) {
				if flows := mine(batch); len(flows) > 0 && observe != nil {
					if err := observe(ctx, flows); err != nil {
						return nil, err
					}
				}
				return batch, nil
			},
			Arrived: func(batch []Row) []Row { mine(batch); return batch },
			Add: func(last bool) []Row {
				if last {
					mu.Lock()
					delete(ahead, day)
					mu.Unlock()
				}
				return nil
			},
		})
		total += n
		if err != nil {
			return total, window, fmt.Errorf("reprocessing %s: %w", PartitionName(TableFlows, day), err)
		}
		// Flows of later days reach back at most rollup.MaxSpread, so earlier days are complete.
		for _, tg := range targets {
			for _, d := range tg.acc.Days(day) {
				if err := rebuild(tg.t, tg.acc, d); err != nil {
					return total, window, err
				}
			}
		}
		if progress != nil {
			progress(day, n)
		}
	}
	// The rest: the last days, and days of the window with none of the Exporter's new rows,
	// which still lose its old ones.
	for _, tg := range targets {
		rest, err := st.Days(ctx, tg.t)
		if err != nil {
			return total, window, err
		}
		rest = append(rest, tg.acc.Days(days[len(days)-1].Add(48*time.Hour))...)
		for _, day := range rest {
			if day.Before(window) || tg.acc.Closed(day) {
				continue
			}
			if err := rebuild(tg.t, tg.acc, day); err != nil {
				return total, window, err
			}
		}
	}
	if err := st.RebuildDomainRollups(ctx, exporter, window); err != nil {
		return total, window, fmt.Errorf("recounting Domain Rollups: %w", err)
	}
	return total, window, nil
}

// flowDay is the raw day a Flow is filed under.
func flowDay(f *flow.Flow) time.Time { return f.End.UTC().Truncate(24 * time.Hour) }
