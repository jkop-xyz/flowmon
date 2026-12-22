package flowdata

import (
	"net/netip"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// Arrivals is how an engine tells a RewriteDay in progress, and those that Follow, what was
// written meanwhile. The engine calls Wrote and Landed before it lets go of the lock
// that keeps a rewrite's start and swap apart from writes.
type Arrivals[K comparable] struct {
	mu   sync.Mutex
	days map[K]*Arrival
	see  map[*func([]flow.Flow)]bool
}

// Arrival is what was written to one day since its rewrite began.
type Arrival struct {
	mu   sync.Mutex
	rows []Row
	// fillSince and fillName are a FillDomains made on the day meanwhile, whose names the
	// rewritten rows lack.
	fillSince time.Time
	fillName  func(local, remote netip.Addr, start time.Time) string
}

// Begin starts keeping what is written to day.
func (a *Arrivals[K]) Begin(day K) *Arrival {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.days == nil {
		a.days = map[K]*Arrival{}
	}
	ar := &Arrival{}
	a.days[day] = ar
	return ar
}

// End stops it.
func (a *Arrivals[K]) End(day K) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.days, day)
}

// of returns the rewrite of day in progress, or nil.
func (a *Arrivals[K]) of(day K) *Arrival {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.days[day]
}

// Rewriting reports whether day is being rewritten, for a caller that would otherwise not
// make its rows.
func (a *Arrivals[K]) Rewriting(day K) bool { return a.of(day) != nil }

// Wrote says rows were written to day.
func (a *Arrivals[K]) Wrote(day K, rows ...Row) {
	if ar := a.of(day); ar != nil {
		ar.mu.Lock()
		ar.rows = append(ar.rows, rows...)
		ar.mu.Unlock()
	}
}

// Filled says FillDomains named the Flows of day since since.
func (a *Arrivals[K]) Filled(day K, since time.Time, name func(local, remote netip.Addr, start time.Time) string) {
	if ar := a.of(day); ar != nil {
		ar.mu.Lock()
		if ar.fillName == nil || since.Before(ar.fillSince) {
			ar.fillSince = since
		}
		ar.fillName = name
		ar.mu.Unlock()
	}
}

// Take removes and returns the rows kept.
func (ar *Arrival) Take() []Row {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	out := ar.rows
	ar.rows = nil
	return out
}

// Fill returns the FillDomains to make again; name is nil when there is none.
func (ar *Arrival) Fill() (since time.Time, name func(local, remote netip.Addr, start time.Time) string) {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	return ar.fillSince, ar.fillName
}

// Follow registers see for the Flows of each write (ReprocessStore.Follow).
func (a *Arrivals[K]) Follow(see func([]flow.Flow)) (stop func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.see == nil {
		a.see = map[*func([]flow.Flow)]bool{}
	}
	a.see[&see] = true
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.see, &see)
	}
}

// Landed passes the Flows of a write to those that follow.
func (a *Arrivals[K]) Landed(flows []flow.Flow) {
	a.mu.Lock()
	var see []func([]flow.Flow)
	for f := range a.see {
		see = append(see, *f)
	}
	a.mu.Unlock()
	for _, f := range see {
		f(flows)
	}
}
