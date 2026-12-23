package flowdata

import (
	"context"
	"time"
)

// Holder is what choosing a Table asks of an engine.
type Holder interface {
	Days(ctx context.Context, t Table) ([]time.Time, error)
	// Counts says whether t has something in a bucket in [from, to): Interface Counters and
	// Device Health a poll,
	// Rollups and Domain Rollups a Flow. A Flow is counted in its last bucket only; the share
	// of its bytes in earlier ones doesn't make it one of theirs.
	Counts(ctx context.Context, t Table, from, to time.Time) (bool, error)
}

// finest is the Table that answers a query over [from, to): the first of tables, which run
// from the finest to the coarsest, that hasn't lost a day of the range. A day is lost when
// the Table has no partition for it but a coarser one counts Flows that ended on it, or polls. So a
// day before Flowmon's first Flow, or one it was off, costs no detail. One Table answers
// the whole range, because the part before the edge of retention would otherwise read as
// no traffic.
//
// It asks the engine for a list of days, and for what a table counts only when one is missing. A query
// that starts at the coarsest Table asks nothing.
func finest(ctx context.Context, h Holder, from, to time.Time, tables ...Table) (Table, error) {
	best := tables[0]
	for _, coarser := range tables[1:] {
		missing, err := missingDays(ctx, h, best, from, to)
		if err != nil || len(missing) == 0 {
			return best, err
		}
		for _, m := range missing {
			lost, err := h.Counts(ctx, coarser, m[0], m[1])
			if err != nil {
				return best, err
			}
			if lost {
				best = coarser
				break
			}
		}
	}
	return best, nil
}

// missingDays is the days that touch [from, to) and that t has no partition for, as ranges
// of adjacent days.
func missingDays(ctx context.Context, h Holder, t Table, from, to time.Time) ([][2]time.Time, error) {
	days, err := h.Days(ctx, t)
	if err != nil {
		return nil, err
	}
	have := make(map[time.Time]bool, len(days))
	for _, d := range days {
		have[d.UTC()] = true
	}
	var out [][2]time.Time
	for day := Minute.Period(from); day.Before(to); day = Minute.PeriodEnd(day) {
		if have[day] {
			continue
		}
		if n := len(out); n > 0 && out[n-1][1].Equal(day) {
			out[n-1][1] = Minute.PeriodEnd(day)
		} else {
			out = append(out, [2]time.Time{day, Minute.PeriodEnd(day)})
		}
	}
	return out, nil
}

// finestRollups is the Rollups, of the tables minute and hour, that answer [from, to) when
// want is fine enough, and the end of what they count. That is to, except when hour ones
// stand in for lost minutes: an hour can't be cut, so a short range then takes in all of
// its last hour, as it does of its first.
func finestRollups(ctx context.Context, h Holder, want Granularity, minute, hour Table, from, to time.Time) (Granularity, time.Time, error) {
	to = to.UTC()
	if want == Hour {
		return Hour, to, nil
	}
	t, err := finest(ctx, h, from, to, minute, hour)
	if err != nil || t == minute {
		return Minute, to, err
	}
	return Hour, bucketEnd(to, Hour), nil
}

// CounterGranularity is which Interface Counters answer [from, to): minutes for a range
// under a day, hours for a longer one and where the minutes of a day of it are gone.
func CounterGranularity(ctx context.Context, h Holder, from, to time.Time) (Granularity, error) {
	g, _, err := finestRollups(ctx, h, listGranularity(from, to), TableIfaceMinute, TableIfaceHour, from, to)
	return g, err
}

// HealthGranularity is the same choice for Device Health.
func HealthGranularity(ctx context.Context, h Holder, from, to time.Time) (Granularity, error) {
	g, _, err := finestRollups(ctx, h, listGranularity(from, to), TableHealthMinute, TableHealthHour, from, to)
	return g, err
}

// bucketEnd is the end of the last bucket of g that starts before to.
func bucketEnd(to time.Time, g Granularity) time.Time {
	return to.Add(g.Bucket() - 1).Truncate(g.Bucket())
}

// listGranularity is how fine ranked lists and totals over [from, to) need their Rollups:
// a range of a day or more is answered by the hour.
func listGranularity(from, to time.Time) Granularity {
	if to.Sub(from) >= 24*time.Hour {
		return Hour
	}
	return Minute
}
