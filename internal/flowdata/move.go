package flowdata

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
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
	_ storemove.Side     = (*Side)(nil)
	_ storemove.Counter  = (*Side)(nil)
	_ storemove.Comparer = (*Side)(nil)
)

// sameSums reports whether two lists of sums are equal to the precision floats that were
// added in a different order have.
func sameSums(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-9*math.Max(1, math.Max(math.Abs(a[i]), math.Abs(b[i]))) {
			return false
		}
	}
	return true
}

// Differ lists the days on which this side and other differ, Table by Table: in how many
// rows each holds, and in the sums of the numeric columns (SumColumns), which catch a write
// that landed half, or not at all, on a row that was already there. The Sets are compared
// by their rows and sums. It compacts both first.
func (s *Side) Differ(ctx context.Context, other storemove.Side, days []time.Time) ([]time.Time, error) {
	o, ok := other.(*Side)
	if !ok {
		return nil, fmt.Errorf("can't compare with a %T", other)
	}
	for _, side := range []*Side{s, o} {
		if err := side.Store.Compact(ctx); err != nil {
			return nil, fmt.Errorf("compacting before a comparison: %w", err)
		}
	}
	pa, err := s.tableDays(ctx)
	if err != nil {
		return nil, err
	}
	pb, err := o.tableDays(ctx)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var out []time.Time
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(countParallel)
	for _, d := range days {
		d = storemove.Day(d)
		g.Go(func() error {
			same, err := s.sameDay(gctx, o, d, pa, pb)
			if err != nil {
				return err
			}
			if !same {
				mu.Lock()
				out = append(out, d)
				mu.Unlock()
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Side) sameDay(ctx context.Context, o *Side, d time.Time, pa, pb map[Table]map[time.Time]bool) (bool, error) {
	if d.Equal(SetsDay) {
		for _, set := range AllSets {
			na, err := s.Store.CountSet(ctx, set)
			if err != nil {
				return false, err
			}
			nb, err := o.Store.CountSet(ctx, set)
			if err != nil {
				return false, err
			}
			sa, err := s.Store.SumSet(ctx, set)
			if err != nil {
				return false, err
			}
			sb, err := o.Store.SumSet(ctx, set)
			if err != nil {
				return false, err
			}
			if na != nb || !sameSums(sa, sb) {
				return false, nil
			}
		}
		return true, nil
	}
	for _, t := range Tables {
		if !pa[t][d] && !pb[t][d] {
			continue
		}
		na, err := s.Store.CountDay(ctx, t, d)
		if err != nil {
			return false, err
		}
		nb, err := o.Store.CountDay(ctx, t, d)
		if err != nil {
			return false, err
		}
		if na != nb {
			return false, nil
		}
		sa, err := s.Store.SumDay(ctx, t, d)
		if err != nil {
			return false, err
		}
		sb, err := o.Store.SumDay(ctx, t, d)
		if err != nil {
			return false, err
		}
		if !sameSums(sa, sb) {
			return false, nil
		}
	}
	return true, nil
}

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

// DropDay drops the day of every Table. SetsDay clears the Sets, which the mover reaches
// first of all days, since they sort oldest.
func (s *Side) DropDay(ctx context.Context, day time.Time) error {
	day = storemove.Day(day)
	if day.Equal(SetsDay) {
		return s.Store.DropSets(ctx)
	}
	// Dropping raw Flows builds the day's Top Remote IPs list first, which is wasted on a day
	// that is going: they are emptied, which builds nothing, before they are dropped.
	raw, err := s.Store.Days(ctx, TableFlows)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(raw, day.Equal) {
		if err := s.Store.ReplaceDay(ctx, TableFlows, day, func(func([]Row) error) error { return nil }); err != nil {
			return fmt.Errorf("emptying %s of %s: %w", TableFlows, day.Format("2006-01-02"), err)
		}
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
	// Busy, when set, says why a move can't start now, such as a reprocess that is running.
	Busy func() error
}

var (
	_ storemove.Subject = MoveSubject{}
	_ storemove.Toucher = MoveSubject{}
)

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
func (s MoveSubject) BeginDual(ctx context.Context, to storemove.Side, gate *storemove.Gate) error {
	return s.Router.beginDual(ctx, to.(*Side), gate)
}
func (s MoveSubject) CancelDual() { s.Router.cancelDual() }
func (s MoveSubject) Promote() storemove.Side {
	if old := s.Router.promote(); old != nil {
		return old
	}
	return nil
}

// Ready says whether the old engine can be read, which it can't when it was down at start.
func (s MoveSubject) Ready() error {
	if u, ok := s.Router.read().(Unavailable); ok {
		return u.err
	}
	if s.Busy != nil {
		return s.Busy()
	}
	return nil
}

// TakeStale lists the days the new engine may lack data on, and forgets them.
func (s MoveSubject) TakeStale() []time.Time { return s.Router.takeStale() }

// TakeTouched lists the days written to or dropped since it was last asked.
func (s MoveSubject) TakeTouched() []time.Time { return s.Router.takeTouched() }

// Quiet says whether the move is copying (false) or not (true).
func (s MoveSubject) Quiet(ctx context.Context, q bool) error { return s.Router.quietly(ctx, q) }
