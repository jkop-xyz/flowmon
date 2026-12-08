package flowdata

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// ReprocessStore is what Reprocess needs of a Store.
type ReprocessStore interface {
	Days
	DomainRollupsBuilt(ctx context.Context) (time.Time, error)
}

// Reprocess re-classifies one Exporter's raw Flows from the start of from's UTC day (or
// the oldest raw day, if later) and rebuilds that Exporter's Rollups and Domain Rollups
// from there, using only the day operations. Rollups before the window, and other
// Exporters' data, are left as they were. Each day is replaced on its own, so ingest only
// pauses briefly. progress, if set, is called after each day. observe, if set, sees the
// Exporter's reclassified Flows, for state that follows them such as Device addresses.
// It returns the number of Flows rewritten and the start of the window.
func Reprocess(ctx context.Context, st ReprocessStore, exporter netip.Addr, from time.Time, classify func(*flow.Flow),
	progress func(day time.Time, flows int), observe func(ctx context.Context, flows []flow.Flow) error) (int, time.Time, error) {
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
	built, err := st.DomainRollupsBuilt(ctx)
	if err != nil {
		return 0, window, err
	}

	// The Exporter's Rollups from the window on are counted again from its Flows.
	type target struct {
		t     Table
		take  func(cut time.Time) map[time.Time][]Row
		fresh func(batch []flow.Flow)
	}
	var targets []*target
	for _, g := range []Granularity{Minute, Hour} {
		acc := NewRollupAcc(g, window)
		t := TableRollupMinute
		if g == Hour {
			t = TableRollupHour
		}
		targets = append(targets, &target{t: t, take: acc.Take, fresh: acc.Add})
	}
	if !built.IsZero() {
		for _, g := range []Granularity{Minute, Hour} {
			acc := NewDomainAcc(g, window)
			t := TableDomainMinute
			if g == Hour {
				t = TableDomainHour
			}
			counted := func(batch []flow.Flow) {
				var in []flow.Flow
				for _, f := range batch {
					if (f.Direction == flow.DirectionInbound || f.Direction == flow.DirectionOutbound) && f.Local.IsValid() && f.Received.Before(built) {
						in = append(in, f)
					}
				}
				acc.Add(in)
			}
			targets = append(targets, &target{t: t, take: acc.Take, fresh: counted})
		}
	}
	done := map[Table]map[time.Time]bool{}
	// replace makes day of a Rollup table its other Exporters' rows plus the new ones.
	replace := func(tg *target, day time.Time, fresh []Row) error {
		if done[tg.t] == nil {
			done[tg.t] = map[time.Time]bool{}
		}
		done[tg.t][day] = true
		return st.ReplaceDay(ctx, tg.t, day, func(yield func([]Row) error) error {
			err := st.ExportDay(ctx, tg.t, day, func(batch []Row) error {
				keep := batch[:0:0]
				for _, r := range batch {
					if str(r[1]) != exporter.String() {
						keep = append(keep, r)
					}
				}
				return yield(keep)
			})
			if err != nil {
				return err
			}
			return yield(fresh)
		})
	}
	flush := func(cut time.Time) error {
		for _, tg := range targets {
			for day, rows := range tg.take(cut) {
				if err := replace(tg, day, rows); err != nil {
					return fmt.Errorf("rewriting %s: %w", PartitionName(tg.t, day), err)
				}
			}
		}
		return nil
	}

	total := 0
	for _, day := range days {
		n := 0
		err := st.ReplaceDay(ctx, TableFlows, day, func(yield func([]Row) error) error {
			return st.ExportDay(ctx, TableFlows, day, func(batch []Row) error {
				var mine []flow.Flow
				for i, r := range batch {
					if str(r[0]) != exporter.String() {
						continue
					}
					f := FlowFromRow(r)
					classify(&f)
					batch[i] = FlowRow(&f)
					mine = append(mine, f)
				}
				n += len(mine)
				if len(mine) > 0 {
					for _, tg := range targets {
						tg.fresh(mine)
					}
					if observe != nil {
						if err := observe(ctx, mine); err != nil {
							return err
						}
					}
				}
				return yield(batch)
			})
		})
		total += n
		if err != nil {
			return total, window, fmt.Errorf("reprocessing %s: %w", PartitionName(TableFlows, day), err)
		}
		// Flows of later days reach back at most rollup.MaxSpread, so earlier days are complete.
		if err := flush(day); err != nil {
			return total, window, err
		}
		if progress != nil {
			progress(day, n)
		}
	}
	if err := flush(days[len(days)-1].Add(48 * time.Hour)); err != nil {
		return total, window, err
	}
	// Days of the window with none of the Exporter's new rows still lose its old ones.
	for _, tg := range targets {
		existing, err := st.Days(ctx, tg.t)
		if err != nil {
			return total, window, err
		}
		for _, day := range existing {
			if day.Before(window) || done[tg.t][day] {
				continue
			}
			if err := replace(tg, day, nil); err != nil {
				return total, window, fmt.Errorf("rewriting %s: %w", PartitionName(tg.t, day), err)
			}
		}
	}
	return total, window, nil
}
