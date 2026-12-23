package logstore

import (
	"context"
	"errors"
	"log/slog"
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
	// SourceRetention is how long each listed Data Source's lines are kept, when that is
	// shorter than RetentionDays, read each run. It needs an Engine that is a SourcePruner.
	SourceRetention func() map[string]time.Duration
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
	for {
		if err := k.Once(ctx); err != nil && ctx.Err() == nil {
			k.logger().Error("applying Log Store retention and budget", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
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
	now := time.Now()
	if k.Now != nil {
		now = k.Now()
	}
	now = now.UTC()
	today := Day(now)
	days, err := k.Engine.Days(ctx)
	if err != nil {
		return err
	}
	if keep := k.RetentionDays(); keep > 0 {
		cut := now.Add(-time.Duration(keep) * 24 * time.Hour)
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
	if err := k.pruneSources(ctx, now); err != nil {
		k.logger().Error("pruning a Data Source's old lines", "err", err)
	}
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

// pruneSources deletes the lines of each Data Source with its own retention that are
// older than it. It ends at the first failure, so that an engine that keeps each delete
// waiting holds the disk budget up only once a run.
func (k *Keeper) pruneSources(ctx context.Context, now time.Time) error {
	pr, ok := k.Engine.(SourcePruner)
	if !ok || k.SourceRetention == nil {
		return nil
	}
	var queued []error
	for source, keep := range k.SourceRetention() {
		if keep <= 0 {
			continue
		}
		n, err := pr.PruneSource(ctx, source, now.Add(-keep))
		if errors.Is(err, ErrPruneQueued) {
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
