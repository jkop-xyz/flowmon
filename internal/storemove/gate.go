package storemove

import (
	"context"
	"sync"
	"time"
)

// Day is the UTC midnight that starts t's day, the one form of a day the mover uses.
func Day(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

// Gate keeps a write out of a day while the mover replaces that day on the new engine.
//
// ImportDay replaces a day all at once, so a line written to the new engine while its day
// is being copied would be wiped, or would be missing from a copy read a moment earlier.
// The write path of a store that is moving takes the Gate around each write: a write waits
// while its days are held, and a hold waits for the writes already under way. Only the day
// being copied is held, so almost every write goes straight through.
type Gate struct {
	mu   sync.Mutex
	cond *sync.Cond
	// held are the days being copied; all is set while every day is held.
	held map[time.Time]bool
	all  bool
	// writing counts the writes under way, in total and per day.
	writing    int
	writingDay map[time.Time]int
}

// NewGate returns a Gate with nothing held.
func NewGate() *Gate {
	g := &Gate{held: map[time.Time]bool{}, writingDay: map[time.Time]int{}}
	g.cond = sync.NewCond(&g.mu)
	return g
}

// Write waits until none of days is held, then registers a write of them. Call done when
// the write has finished on every engine.
func (g *Gate) Write(days []time.Time) (done func()) {
	days = distinct(days)
	g.mu.Lock()
	for g.blocked(days) {
		g.cond.Wait()
	}
	g.writing++
	for _, d := range days {
		g.writingDay[d]++
	}
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.writing--
		for _, d := range days {
			if g.writingDay[d]--; g.writingDay[d] == 0 {
				delete(g.writingDay, d)
			}
		}
		g.cond.Broadcast()
		g.mu.Unlock()
	}
}

func (g *Gate) blocked(days []time.Time) bool {
	if g.all {
		return true
	}
	for _, d := range days {
		if g.held[d] {
			return true
		}
	}
	return false
}

// Hold stops writes to day and waits for those under way. Call release to let them go on.
// It fails only when ctx ends first.
func (g *Gate) Hold(ctx context.Context, day time.Time) (release func(), err error) {
	day = Day(day)
	g.mu.Lock()
	for g.all || g.held[day] {
		g.cond.Wait()
	}
	g.held[day] = true
	stop := context.AfterFunc(ctx, g.wake)
	defer stop()
	for g.writingDay[day] > 0 && ctx.Err() == nil {
		g.cond.Wait()
	}
	if err := ctx.Err(); err != nil {
		delete(g.held, day)
		g.cond.Broadcast()
		g.mu.Unlock()
		return nil, err
	}
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		delete(g.held, day)
		g.cond.Broadcast()
		g.mu.Unlock()
	}, nil
}

// HoldAll stops every write and waits for those under way, so counts can be compared
// while nothing changes. It fails only when ctx ends first.
func (g *Gate) HoldAll(ctx context.Context) (release func(), err error) {
	g.mu.Lock()
	for g.all {
		g.cond.Wait()
	}
	g.all = true
	stop := context.AfterFunc(ctx, g.wake)
	defer stop()
	for g.writing > 0 && ctx.Err() == nil {
		g.cond.Wait()
	}
	if err := ctx.Err(); err != nil {
		g.all = false
		g.cond.Broadcast()
		g.mu.Unlock()
		return nil, err
	}
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.all = false
		g.cond.Broadcast()
		g.mu.Unlock()
	}, nil
}

// wake lets a waiter notice that its context ended.
func (g *Gate) wake() {
	g.mu.Lock()
	g.cond.Broadcast()
	g.mu.Unlock()
}

func distinct(days []time.Time) []time.Time {
	out := make([]time.Time, 0, len(days))
	seen := map[time.Time]bool{}
	for _, d := range days {
		if d = Day(d); !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}
