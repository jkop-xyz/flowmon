package logstore

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// purgesKey is the setting Purges are kept under, as a JSON list of purges, oldest first.
const purgesKey = "logs.purge"

const (
	// purgeSettle is how long the purge of a deleted Data Source goes on after it was asked:
	// lines of it can still wait in the write queue then.
	purgeSettle = 10 * time.Minute
	// purgeGiveUp is how long a purge that fails is tried again.
	purgeGiveUp = 7 * 24 * time.Hour
	// maxPurges is how many purges may wait at a time.
	maxPurges = 100
)

// ErrTooManyPurges means that maxPurges wait already.
var ErrTooManyPurges = errors.New("logstore: too many deletes are waiting")

// ErrNoPurge means that no purge has that ID, or that it was given up or ended long ago.
var ErrNoPurge = errors.New("logstore: no such delete")

// PurgeState keeps the asked purges over a restart. *flowstore.Store implements it.
type PurgeState interface {
	Setting(ctx context.Context, key string) (string, bool, error)
	SetSettings(ctx context.Context, values map[string]string) error
}

// purge is lines a user wants deleted.
type purge struct {
	ID     string    `json:"id"`
	Filter Filter    `json:"filter"`
	Asked  time.Time `json:"asked"`
	// Settle makes the purge go on for purgeSettle.
	Settle bool `json:"settle,omitempty"`
}

// Purges are the lines that users asked to delete. The Keeper deletes them: a delete can take
// long, or fail while the Log Store can't be reached, and is tried again until it is done.
type Purges struct {
	state PurgeState
	wake  chan struct{}

	mu    sync.Mutex
	asked []purge
	// gone is how many lines each purge deleted so far, once all its lines were deleted at
	// least once.
	gone   map[string]int64
	passed chan struct{} // closed after each pass
}

// LoadPurges returns the purges that a restart interrupted.
func LoadPurges(ctx context.Context, state PurgeState) (*Purges, error) {
	p := &Purges{state: state, wake: make(chan struct{}, 1), gone: map[string]int64{}, passed: make(chan struct{})}
	v, ok, err := state.Setting(ctx, purgesKey)
	if err != nil {
		return nil, err
	}
	if ok && v != "" {
		if err := json.Unmarshal([]byte(v), &p.asked); err != nil {
			return nil, fmt.Errorf("the setting %s: %w", purgesKey, err)
		}
	}
	return p, nil
}

// AddSource asks for every line of a Data Source that is deleted, also those a sender with a
// clock that is ahead sent. It returns what Wait takes.
func (p *Purges) AddSource(ctx context.Context, source string, now time.Time) (string, error) {
	return p.add(ctx, purge{Filter: Filter{Sources: []string{source}}, Asked: now.UTC(), Settle: true})
}

// Add asks for the lines f matches. When f.To isn't set, that is the lines up to now.
func (p *Purges) Add(ctx context.Context, f Filter, now time.Time) (string, error) {
	if f.To.IsZero() {
		f.To = now
	}
	f.Limit = 0
	return p.add(ctx, purge{Filter: f, Asked: now.UTC()})
}

func (p *Purges) add(ctx context.Context, a purge) (string, error) {
	if err := a.Filter.ValidateDelete(); err != nil {
		return "", err
	}
	if slices.Contains(a.Filter.Sources, FlowmonSource) || slices.Contains(a.Filter.Sources, "") {
		return "", fmt.Errorf("%w: only a Data Source's lines can be deleted", ErrBadFilter)
	}
	a.ID = rand.Text()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.asked) >= maxPurges {
		return "", ErrTooManyPurges
	}
	if err := p.save(ctx, append(slices.Clone(p.asked), a)); err != nil {
		return "", err
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return a.ID, nil
}

// Wait waits until the lines of the purge id were deleted, or ctx ends. It returns how many
// there were and whether they are gone, or ErrNoPurge.
func (p *Purges) Wait(ctx context.Context, id string) (int64, bool, error) {
	for {
		p.mu.Lock()
		n, done := p.gone[id]
		waits := slices.ContainsFunc(p.asked, func(a purge) bool { return a.ID == id })
		passed := p.passed
		p.mu.Unlock()
		switch {
		case done:
			return n, true, nil
		case !waits:
			return 0, false, ErrNoPurge
		}
		select {
		case <-passed:
		case <-ctx.Done():
			return 0, false, nil
		}
	}
}

// save stores next and takes it over. p.mu is held.
func (p *Purges) save(ctx context.Context, next []purge) error {
	v := ""
	if len(next) > 0 {
		b, err := json.Marshal(next)
		if err != nil {
			return err
		}
		v = string(b)
	}
	if err := p.state.SetSettings(ctx, map[string]string{purgesKey: v}); err != nil {
		return err
	}
	p.asked = next
	return nil
}

// run deletes the lines of every purge. One that settles ends once there was nothing left to
// delete purgeSettle after it was asked, the others once their lines were deleted. A failure
// ends the pass, and the purge that failed is the last of the next one, so that it holds up
// no other for good.
func (p *Purges) run(ctx context.Context, e LineDeleter, now time.Time, deleted func(f Filter, lines int64)) error {
	p.mu.Lock()
	asked := slices.Clone(p.asked)
	p.mu.Unlock()
	if len(asked) == 0 {
		return nil
	}
	defer func() {
		p.mu.Lock()
		close(p.passed)
		p.passed = make(chan struct{})
		p.mu.Unlock()
	}()
	var errs []error
	for _, a := range asked {
		n, err := e.DeleteLines(ctx, a.Filter)
		if n > 0 {
			deleted(a.Filter, n)
		}
		if err != nil {
			errs = append(errs, err)
			gaveUp := errors.Is(err, ErrBadFilter) || now.Sub(a.Asked) >= purgeGiveUp
			if serr := p.failed(ctx, a, gaveUp); serr != nil {
				errs = append(errs, serr)
			}
			if gaveUp {
				errs = append(errs, fmt.Errorf("the delete asked for at %s is given up", a.Asked.Format(time.RFC3339)))
			}
			if gaveUp || errors.Is(err, ErrDeleteQueued) {
				continue // the others get their turn
			}
			break
		}
		if err := p.done(ctx, a, n, !a.Settle || n == 0 && now.Sub(a.Asked) >= purgeSettle); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// failed puts a at the end, or takes it out.
func (p *Purges) failed(ctx context.Context, a purge, gaveUp bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := without(p.asked, a.ID)
	if !gaveUp {
		next = append(next, a)
	}
	return p.save(ctx, next)
}

// done notes that a's lines, n this time, are gone, and takes a out when it has ended.
func (p *Purges) done(ctx context.Context, a purge, n int64, ended bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.gone) >= 10*maxPurges {
		clear(p.gone) // pages ask every few seconds, so these were read long ago
	}
	p.gone[a.ID] += n
	if !ended {
		return nil
	}
	return p.save(ctx, without(p.asked, a.ID))
}

func without(ps []purge, id string) []purge {
	return slices.DeleteFunc(slices.Clone(ps), func(a purge) bool { return a.ID == id })
}
