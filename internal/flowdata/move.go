package flowdata

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// Moving Flow Data between engines uses the generic mover in internal/storemove. To it a
// "day" is a UTC day of every Table at once, and its "records" are the rows of every Table
// that day (not the Flows alone), so the counts of both engines are compared across Raw
// Flows, DNS Queries, Rollups, Domain Rollups, Interface Counters, Device Health, SNMP
// hours and Top Remote IPs together. The Sets, which have no day, are one more day, SetsDay.

// SetsDay stands for the Sets (ASN Owners, first-seen records, markers) among the days of a
// move. It is the Unix epoch, a day no Flow Data has.
var SetsDay = time.Unix(0, 0).UTC()

// Side is one engine's copy of Flow Data, as the mover sees it.
type Side struct {
	Store Store
	// Closer closes the engine when the mover is done with it. It is nil for an engine
	// something else closes: the built-in DuckDB lives in the Flow Store's file.
	Closer func() error
}

var (
	_ storemove.Side    = (*Side)(nil)
	_ storemove.Counter = (*Side)(nil)
)

// Close closes the engine.
func (s *Side) Close() error {
	if s == nil || s.Closer == nil {
		return nil
	}
	return s.Closer()
}

// tableDays lists the days each Table has, for the days a mover cares about.
func (s *Side) tableDays(ctx context.Context) (map[Table]map[time.Time]bool, error) {
	out := map[Table]map[time.Time]bool{}
	for _, t := range Tables {
		days, err := s.Store.Days(ctx, t)
		if err != nil {
			return nil, fmt.Errorf("listing the days of %s: %w", t, err)
		}
		set := make(map[time.Time]bool, len(days))
		for _, d := range days {
			set[storemove.Day(d)] = true
		}
		out[t] = set
	}
	return out, nil
}

// Days lists the UTC days any Table has data for, oldest first, and SetsDay first of all.
// A month of hour Rollups lists all its days, which count as days with no data.
func (s *Side) Days(ctx context.Context) ([]time.Time, error) {
	per, err := s.tableDays(ctx)
	if err != nil {
		return nil, err
	}
	all := map[time.Time]bool{SetsDay: true}
	for _, set := range per {
		for d := range set {
			all[d] = true
		}
	}
	days := make([]time.Time, 0, len(all))
	for d := range all {
		days = append(days, d)
	}
	slices.SortFunc(days, func(a, b time.Time) int { return a.Compare(b) })
	return days, nil
}

// CountDay is how many rows every Table holds for day.
func (s *Side) CountDay(ctx context.Context, day time.Time) (int64, error) {
	m, err := s.CountDays(ctx, []time.Time{day})
	return m[storemove.Day(day)], err
}

// countParallel is how many counts run at once.
const countParallel = 8

// CountDays counts several days at once, asking only the Tables that have each day. It
// compacts first, since a Rollup is counted by its rows and DuckDB holds a row per write
// until it is compacted, where ClickHouse sums them as it reads.
func (s *Side) CountDays(ctx context.Context, days []time.Time) (map[time.Time]int64, error) {
	if err := s.Store.Compact(ctx); err != nil {
		return nil, fmt.Errorf("compacting before a count: %w", err)
	}
	per, err := s.tableDays(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[time.Time]int64, len(days))
	counts := make([]atomic.Int64, len(days))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(countParallel)
	for i, d := range days {
		d = storemove.Day(d)
		out[d] = 0
		if d.Equal(SetsDay) {
			g.Go(func() error {
				for _, set := range AllSets {
					n, err := s.Store.CountSet(gctx, set)
					if err != nil {
						return err
					}
					counts[i].Add(n)
				}
				return nil
			})
			continue
		}
		for _, t := range Tables {
			if !per[t][d] {
				continue
			}
			g.Go(func() error {
				n, err := s.Store.CountDay(gctx, t, d)
				if err != nil {
					return fmt.Errorf("counting %s of %s: %w", t, d.Format("2006-01-02"), err)
				}
				counts[i].Add(n)
				return nil
			})
		}
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for i, d := range days {
		out[storemove.Day(d)] = counts[i].Load()
	}
	return out, nil
}

// DropDay drops the day of every Table, raw Flows first, so their Top Remote IPs are built
// before the Top Remote IPs go. SetsDay clears the Sets.
func (s *Side) DropDay(ctx context.Context, day time.Time) error {
	day = storemove.Day(day)
	if day.Equal(SetsDay) {
		return s.Store.DropSets(ctx)
	}
	for _, t := range Tables {
		if _, err := s.Store.DropDay(ctx, t, day); err != nil {
			return fmt.Errorf("dropping %s of %s: %w", t, day.Format("2006-01-02"), err)
		}
	}
	return nil
}

// copySets makes the new engine's Sets hold everything the old one's do. Merging is
// repeatable and in any order, so it needs no cut: a write that lands on both engines
// meanwhile is merged with itself.
func copySets(ctx context.Context, from, to Store) (int64, error) {
	for _, set := range AllSets {
		err := to.ImportSet(ctx, set, func(yield func([]Row) error) error { return from.ExportSet(ctx, set, yield) })
		if err != nil {
			return 0, fmt.Errorf("copying %s: %w", set, err)
		}
	}
	var n int64
	for _, set := range AllSets {
		c, err := to.CountSet(ctx, set)
		if err != nil {
			return 0, err
		}
		n += c
	}
	return n, nil
}

// MoveSubject adapts a Router to the mover, so Flow Data can move between engines.
type MoveSubject struct {
	Router *Router
	// Opener opens the engine with the given ID (storemove.Builtin or a connection's).
	Opener func(ctx context.Context, id string) (*Side, error)
}

var _ storemove.Subject = MoveSubject{}

func (s MoveSubject) Open(ctx context.Context, id string) (storemove.Side, error) {
	side, err := s.Opener(ctx, id)
	if err != nil {
		// Not side itself: a nil pointer would make a non-nil Side.
		return nil, err
	}
	return side, nil
}
func (s MoveSubject) Active() storemove.Side { return s.Router.Active() }

// CopyDay replaces the day on every Table of the new engine (Router.copyDay).
func (s MoveSubject) CopyDay(ctx context.Context, from, to storemove.Side, day time.Time) (int64, error) {
	return s.Router.copyDay(ctx, from.(*Side), to.(*Side), day)
}
func (s MoveSubject) BeginDual(to storemove.Side, gate *storemove.Gate) {
	s.Router.beginDual(to.(*Side), gate)
}
func (s MoveSubject) CancelDual() { s.Router.cancelDual() }
func (s MoveSubject) Promote() storemove.Side {
	if old := s.Router.promote(); old != nil {
		return old
	}
	return nil
}
