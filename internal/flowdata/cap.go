package flowdata

import (
	"context"
	"sort"
	"sync"
	"time"
)

// CapStatus is what the disk cap found and did.
type CapStatus struct {
	// Max is the cap in bytes; 0 means there is none.
	Max int64
	// Checked is when the cap was last enforced.
	Checked time.Time
	// Over is set when the Flow Store was still above Max after dropping everything the
	// cap may drop now.
	Over bool
	// Waiting is set when the cap found days it may drop that the Flow Store would not drop
	// yet, because Flow Data is moving between engines and Domain Rollups are behind them. A day
	// that waits for late Flows doesn't set it.
	Waiting bool
	// LastDrop is when the cap last dropped data, and Dropped the partitions it dropped then.
	LastDrop time.Time
	Dropped  []string
}

// Cap enforces the disk cap and remembers what it did.
type Cap struct {
	// Hold, if set, says that the cap must wait, because a Reprocess runs: the rows it stages
	// make the Flow Data larger until it is done, and dropping days wouldn't help that. Set it
	// before the first Enforce.
	Hold func() bool

	mu     sync.Mutex
	status CapStatus
}

// Status returns what the disk cap last found and did.
func (c *Cap) Status() CapStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.status
	s.Dropped = append([]string(nil), s.Dropped...)
	return s
}

// capKeepMinute is how much of the newest minute Rollups the cap never drops: once raw
// days are gone, they are the finest data left for recent charts.
const capKeepMinute = 24 * time.Hour

// Enforce drops the oldest data until the Flow Data takes at most max bytes, using only
// the day operations: whole days of DNS Queries first, oldest first, then raw days, then
// minute Rollup days. Every Flow is rolled up as it is written (but for a crash between the inserts of one batch), and a raw day's daily Top
// Remote IPs are built before it goes, so only detail is lost.
//
// It never drops a raw day that can still get Flows, which is one that ended less than
// lateFor ago (ingest's Pipeline.LateFor): a late Flow would bring the day back with only
// itself in it, and Reprocess would rebuild the day's Rollups from that. Nor does it drop a
// DNS day that recent, the last day of minute Rollups, or hour Rollups, which hold the long
// history and take little space. While such a raw or DNS day waits, it drops no minute
// Rollups either: they can't be rebuilt once their raw day is gone, and the day that waits
// may be enough. Then the Flow Data stays above max, Status says so, and a later call drops
// the day once no Flow can come. While Hold says so it does nothing, and Status stays as it was.
func (c *Cap) Enforce(ctx context.Context, st Store, max int64, now time.Time, lateFor time.Duration) ([]string, error) {
	var dropped []string
	over, waiting, held := false, false, false
	skip := map[dayOf]bool{}
	err := func() error {
		for {
			size, err := st.Size(ctx)
			// Asked after Size, so a Reprocess that began since the last round is noticed too.
			// It can also be why Size failed.
			if c.Hold != nil && c.Hold() {
				held = true
				return nil
			}
			if err != nil {
				return err
			}
			if size <= max {
				return nil
			}
			t, day, ok, err := capVictim(ctx, st, now, lateFor, skip)
			if err != nil {
				return err
			}
			if !ok {
				over = true
				return nil
			}
			did, err := st.DropDay(ctx, t, day)
			if err != nil {
				return err
			}
			if !did {
				// The Flow Store held the day back: go on to the next, and never call it dropped.
				skip[dayOf{t, day}] = true
				waiting = true
				continue
			}
			dropped = append(dropped, PartitionName(t, day))
		}
	}()
	c.mu.Lock()
	c.status.Max = max
	if err == nil && !held {
		c.status.Checked, c.status.Over, c.status.Waiting = now, over, waiting
	}
	if len(dropped) > 0 {
		c.status.LastDrop, c.status.Dropped = now, dropped
	}
	c.mu.Unlock()
	return dropped, err
}

// dayOf is a day of a Table.
type dayOf struct {
	t   Table
	day time.Time
}

// capVictim picks the next day the cap drops: days of DNS Queries, then raw days, then
// minute days oldest first. A day's minute Domain Rollups and Interface Counters go
// with, or before, that day's minute Rollups. No minute day goes while a day of DNS Queries
// or raw Flows that has ended only waits for late Flows.
func capVictim(ctx context.Context, st Store, now time.Time, lateFor time.Duration, skip map[dayOf]bool) (Table, time.Time, bool, error) {
	late := false
	for _, t := range []Table{TableDNS, TableFlows} {
		days, err := st.Days(ctx, t)
		if err != nil {
			return "", time.Time{}, false, err
		}
		for _, d := range days {
			end := d.Add(24 * time.Hour)
			if end.Before(now.Add(-lateFor)) {
				if !skip[dayOf{t, d}] {
					return t, d, true, nil
				}
			} else if !end.After(now) {
				late = true
			}
		}
	}
	if late {
		return "", time.Time{}, false, nil
	}
	type victim struct {
		t    Table
		day  time.Time
		rank int
	}
	var minute []victim
	for _, t := range []Table{TableDomainMinute, TableIfaceMinute, TableRollupMinute} {
		days, err := st.Days(ctx, t)
		if err != nil {
			return "", time.Time{}, false, err
		}
		for _, d := range days {
			if Minute.PeriodEnd(d).Before(now.Add(-capKeepMinute-lateFor)) && !skip[dayOf{t, d}] {
				// The extras go before the Rollups of their day.
				rank := 0
				if t == TableRollupMinute {
					rank = 1
				}
				minute = append(minute, victim{t, d, rank})
			}
		}
	}
	if len(minute) == 0 {
		return "", time.Time{}, false, nil
	}
	sort.Slice(minute, func(i, j int) bool {
		a, b := minute[i], minute[j]
		if !a.day.Equal(b.day) {
			return a.day.Before(b.day)
		}
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		return a.t < b.t
	})
	return minute[0].t, minute[0].day, true, nil
}
