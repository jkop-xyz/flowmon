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
	// cap may drop.
	Over bool
	// LastDrop is when the cap last dropped data, and Dropped the partitions it dropped then.
	LastDrop time.Time
	Dropped  []string
}

// Cap enforces the disk cap and remembers what it did.
type Cap struct {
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
// minute Rollup days. Every Flow is rolled up as it is written (but for a crash between the inserts of one batch on an engine with no transaction), and a raw day's daily Top
// Remote IPs are built before it goes, so only detail is lost. It never drops a raw day
// that may still receive late Flows (it ended less than safeAfter, the largest Watermark,
// ago), nor a DNS day that recent, the last day of minute Rollups, or hour Rollups, which
// hold the long history and take little space. When that isn't enough, Status says so.
func (c *Cap) Enforce(ctx context.Context, st Store, max int64, now time.Time, safeAfter time.Duration) ([]string, error) {
	var dropped []string
	over := false
	err := func() error {
		for {
			size, err := st.Size(ctx)
			if err != nil {
				return err
			}
			if size <= max {
				return nil
			}
			t, day, ok, err := capVictim(ctx, st, now, safeAfter)
			if err != nil {
				return err
			}
			if !ok {
				over = true
				return nil
			}
			if _, err := st.DropDay(ctx, t, day); err != nil {
				return err
			}
			dropped = append(dropped, PartitionName(t, day))
		}
	}()
	c.mu.Lock()
	c.status.Max = max
	if err == nil {
		c.status.Checked, c.status.Over = now, over
	}
	if len(dropped) > 0 {
		c.status.LastDrop, c.status.Dropped = now, dropped
	}
	c.mu.Unlock()
	return dropped, err
}

// capVictim picks the next day the cap drops: days of DNS Queries, then raw days, then
// minute days oldest first. A day's minute Domain Rollups and Interface Counters go
// with, or before, that day's minute Rollups.
func capVictim(ctx context.Context, st Store, now time.Time, safeAfter time.Duration) (Table, time.Time, bool, error) {
	settled := func(t Table) ([]time.Time, error) {
		days, err := st.Days(ctx, t)
		if err != nil {
			return nil, err
		}
		var out []time.Time
		for _, d := range days {
			if d.Add(24 * time.Hour).Before(now.Add(-safeAfter)) {
				out = append(out, d)
			}
		}
		return out, nil
	}
	for _, t := range []Table{TableDNS, TableFlows} {
		days, err := settled(t)
		if err != nil {
			return "", time.Time{}, false, err
		}
		if len(days) > 0 {
			return t, days[0], true, nil
		}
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
			if Minute.PeriodEnd(d).Before(now.Add(-capKeepMinute - safeAfter)) {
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
