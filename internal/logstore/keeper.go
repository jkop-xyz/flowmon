package logstore

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"
)

// Status is what the Keeper last found and did.
type Status struct {
	// MaxBytes is the disk budget; 0 means none.
	MaxBytes int64
	// Checked is when the budget was last enforced.
	Checked time.Time
	// Over is set when the Log Store was still above its budget with nothing left that
	// may be dropped: only the current day remains.
	Over bool
	// LastDrop is when the budget last dropped days, and Dropped the days it dropped then.
	LastDrop time.Time
	Dropped  []time.Time
}

// Keeper applies retention and the disk budget to an Engine, by dropping whole days. It
// uses only Days, DropDay and Disk, so it works for every engine.
type Keeper struct {
	Engine Engine
	// RetentionDays is how many days of logs to keep, read each run so a change applies.
	RetentionDays func() int
	// SourceRetention is how long each listed Data Source's lines are kept instead, shorter
	// or longer than RetentionDays, read each run. It needs an Engine that is a LineDeleter.
	SourceRetention func() map[string]time.Duration
	// Purges are the lines a user wants deleted; nil for none. It needs an Engine that is a
	// LineDeleter. Run deletes them as soon as they are asked for.
	Purges *Purges
	// MaxBytes is the disk budget; 0 means none.
	MaxBytes int64
	Logger   *slog.Logger
	Now      func() time.Time

	mu     sync.Mutex
	status Status
}

// Status returns what the last run found and did.
func (k *Keeper) Status() Status {
	k.mu.Lock()
	defer k.mu.Unlock()
	s := k.status
	s.MaxBytes = k.MaxBytes
	s.Dropped = append([]time.Time(nil), s.Dropped...)
	return s
}

// Run applies retention and the budget now and then every interval, until ctx ends.
func (k *Keeper) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	var asked <-chan struct{}
	if k.Purges != nil {
		asked = k.Purges.wake
	}
	once := func() {
		if err := k.Once(ctx); err != nil && ctx.Err() == nil {
			k.logger().Error("applying Log Store retention and budget", "err", err)
		}
	}
	once()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			once()
		case <-asked:
			k.purge(ctx, k.now())
		}
	}
}

func (k *Keeper) now() time.Time {
	if k.Now != nil {
		return k.Now().UTC()
	}
	return time.Now().UTC()
}

// purge deletes the lines asked for. A failure is logged, and tried again at the next run.
func (k *Keeper) purge(ctx context.Context, now time.Time) {
	d, ok := k.Engine.(LineDeleter)
	if !ok || k.Purges == nil {
		return
	}
	err := k.Purges.run(ctx, d, now, func(f Filter, lines int64) {
		k.logger().Info("deleted the log lines a user asked to delete", "sources", f.Sources, "lines", lines)
	})
	if err != nil && ctx.Err() == nil {
		k.logger().Error("deleting the log lines a user asked to delete; it is tried again", "err", err)
	}
}

func (k *Keeper) logger() *slog.Logger {
	if k.Logger != nil {
		return k.Logger
	}
	return slog.Default()
}

// Once drops the days past retention, then the oldest days, never the current one,
// while the Log Store is over its budget.
func (k *Keeper) Once(ctx context.Context) error {
	now := k.now()
	today := Day(now)
	days, err := k.Engine.Days(ctx)
	if err != nil {
		return err
	}
	keep, own := k.retention()
	if longest := longestOf(keep, own); longest > 0 {
		cut := now.Add(-longest)
		var kept []time.Time
		for _, d := range days {
			if d.Add(24 * time.Hour).After(cut) {
				kept = append(kept, d)
				continue
			}
			if err := k.Engine.DropDay(ctx, d); err != nil {
				return err
			}
			k.logger().Info("retention dropped a day of logs", "day", d.Format("2006-01-02"))
		}
		days = kept
	}
	// A source that can't be pruned must not stop the disk budget from being kept.
	if err := k.pruneSources(ctx, now, keep, own); err != nil {
		k.logger().Error("pruning a Data Source's old lines", "err", err)
	}
	k.purge(ctx, now)
	var dropped []time.Time
	over := false
	if k.MaxBytes > 0 {
		for {
			d, err := k.Engine.Disk(ctx)
			if err != nil {
				return err
			}
			if d.Used <= k.MaxBytes {
				break
			}
			if len(days) == 0 || !days[0].Before(today) {
				over = true
				break
			}
			if err := k.Engine.DropDay(ctx, days[0]); err != nil {
				return err
			}
			dropped = append(dropped, days[0])
			days = days[1:]
		}
	}
	k.mu.Lock()
	wasOver := k.status.Over
	k.status.Checked, k.status.Over = now, over
	if len(dropped) > 0 {
		k.status.LastDrop, k.status.Dropped = now, dropped
	}
	k.mu.Unlock()
	if len(dropped) > 0 {
		k.logger().Warn("the Log Store's disk budget dropped days before their retention ended", "days", len(dropped), "max_bytes", k.MaxBytes)
	}
	if over && !wasOver {
		k.logger().Warn("the Log Store is over its disk budget and only today's logs are left: raise FLOWMON_LOG_STORE_MAX_GB", "max_bytes", k.MaxBytes)
	}
	return nil
}

// retention is how long lines are kept, 0 for always, and how long those of each Data Source
// that has a retention of its own are.
func (k *Keeper) retention() (time.Duration, map[string]time.Duration) {
	keep := time.Duration(max(k.RetentionDays(), 0)) * 24 * time.Hour
	if _, ok := k.Engine.(LineDeleter); !ok || k.SourceRetention == nil {
		return keep, nil
	}
	own := maps.Clone(k.SourceRetention())
	maps.DeleteFunc(own, func(_ string, d time.Duration) bool { return d <= 0 })
	return keep, own
}

// longestOf is how long a day is kept: until no Data Source keeps its lines that long.
func longestOf(keep time.Duration, own map[string]time.Duration) time.Duration {
	if keep == 0 {
		return 0
	}
	for _, d := range own {
		keep = max(keep, d)
	}
	return keep
}

// pruneSources deletes the lines that are past their Data Source's retention on days that
// others keep longer. Like the days, they go once their whole day is past it, so each source
// is deleted from once a day. It ends at the first failure, so that an engine that keeps each
// delete waiting holds the disk budget up only once a run.
func (k *Keeper) pruneSources(ctx context.Context, now time.Time, keep time.Duration, own map[string]time.Duration) error {
	d, ok := k.Engine.(LineDeleter)
	if !ok || len(own) == 0 {
		return nil
	}
	longest := longestOf(keep, own)
	prune := map[string]time.Duration{}
	for source, d := range own {
		if longest == 0 || d < longest {
			prune[source] = d
		}
	}
	if keep > 0 && keep < longest {
		stored, err := k.Engine.CountBy(ctx, Filter{To: Day(now.Add(-keep))}, Group{Column: "source"}, 0)
		if err != nil {
			return err
		}
		for _, s := range stored {
			if _, ok := own[s.Value]; !ok {
				prune[s.Value] = keep
			}
		}
	}
	var queued []error
	for source, keep := range prune {
		n, err := d.DeleteLines(ctx, Filter{Sources: []string{source}, To: Day(now.Add(-keep))})
		if errors.Is(err, ErrDeleteQueued) {
			queued = append(queued, err) // took no time, so the others get their turn
		} else if err != nil {
			return errors.Join(append(queued, err)...)
		}
		if n > 0 {
			k.logger().Info("retention deleted old lines of a Data Source", "source", source, "lines", n)
		}
	}
	return errors.Join(queued...)
}
