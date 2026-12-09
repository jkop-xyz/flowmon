package storemove

import (
	"context"
	"sync"
	"time"
)

// Day is the UTC midnight that starts t's day, the one form of a day the mover uses.
func Day(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

// Gate lets the mover stop every write for the moment it compares the days' counts and
// switches. A store's write path takes the Gate around each write: a write waits only while
// everything is held, and a hold waits for the writes already under way. Copying a day
// never holds writes: the store's write path buffers a copying day's lines for the new
// engine instead (logstore.Router).
type Gate struct {
	mu      sync.Mutex
	cond    *sync.Cond
	all     bool
	writing int
}

// NewGate returns a Gate with nothing held.
func NewGate() *Gate {
	g := &Gate{}
	g.cond = sync.NewCond(&g.mu)
	return g
}

// Write waits while everything is held, then registers a write. Call done when the write
// has finished on every engine.
func (g *Gate) Write() (done func()) {
	g.mu.Lock()
	for g.all {
		g.cond.Wait()
	}
	g.writing++
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.writing--
		g.cond.Broadcast()
		g.mu.Unlock()
	}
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
