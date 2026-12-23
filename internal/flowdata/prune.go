package flowdata

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Pruner drops old Flow Data once, on request, apart from retention.
type Pruner struct {
	ctx     context.Context
	store   Store
	lateFor func() time.Duration
	one     sync.Mutex // one prune at a time
}

// NewPruner returns a Pruner whose prunes end with ctx. lateFor is ingest's Pipeline.LateFor.
func NewPruner(ctx context.Context, st Store, lateFor func() time.Duration) *Pruner {
	return &Pruner{ctx: ctx, store: st, lateFor: lateFor}
}

// PruneResult is what a prune dropped, as ApplyRetention returns it.
type PruneResult struct {
	Dropped []string
	Err     error
}

// Prune drops what is older than r and, like retention, never a day that can still get Flows.
// A zero in r keeps that kind. It goes on when nobody waits for the result any more.
func (p *Pruner) Prune(r Retention, now time.Time) <-chan PruneResult {
	out := make(chan PruneResult, 1)
	go func() {
		p.one.Lock()
		defer p.one.Unlock()
		dropped, err := ApplyRetention(p.ctx, p.store, r, now, p.lateFor())
		if err != nil && p.ctx.Err() == nil {
			slog.Error("deleting old Flow Data", "err", err) // the request may be gone
		}
		out <- PruneResult{dropped, err}
	}()
	return out
}

// Preview returns the days that Prune would drop of the raw Flows, of the DNS Queries and of
// the minute and hour Rollups, by Table, oldest first.
func (p *Pruner) Preview(ctx context.Context, r Retention, now time.Time) (map[Table][]time.Time, error) {
	out := map[Table][]time.Time{}
	for _, t := range []Table{TableFlows, TableDNS, TableRollupMinute, TableRollupHour} {
		keep := r.floor(t, p.lateFor())
		if keep == 0 {
			continue
		}
		days, err := p.store.Days(ctx, t)
		if err != nil {
			return nil, err
		}
		gone := []time.Time{}
		for _, day := range days {
			last := day
			if monthly(t) { // it goes with the last day of its month
				last = time.Date(day.Year(), day.Month()+1, 0, 0, 0, 0, 0, time.UTC)
			}
			if past(last, keep, now) {
				gone = append(gone, day)
			}
		}
		out[t] = gone
	}
	return out, nil
}
