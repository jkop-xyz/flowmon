package logstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"
)

// purgesKey is the setting Purges are kept under, as JSON: Data Source ID to when it was asked.
const purgesKey = "logs.purge"

// purgeSettle is how long a purge goes on after it was asked: lines of the Data Source can
// still wait in the write queue then.
const purgeSettle = 10 * time.Minute

// purgeAhead is how far past now a purge reaches, since a sender's clock can be ahead.
const purgeAhead = 100 * 365 * 24 * time.Hour

// PurgeState keeps the asked purges over a restart. *flowstore.Store implements it.
type PurgeState interface {
	Setting(ctx context.Context, key string) (string, bool, error)
	SetSettings(ctx context.Context, values map[string]string) error
}

// Purges are the deleted Data Sources whose lines are to be deleted too. The Keeper deletes
// them: a delete can take long, or fail while the Log Store can't be reached, and is tried
// again until it is done.
type Purges struct {
	state PurgeState
	wake  chan struct{}

	mu     sync.Mutex
	asked  map[string]time.Time
	clean  map[string]bool // whose lines were deleted at least once
	passed chan struct{}   // closed after each pass
}

// LoadPurges returns the purges that a restart interrupted.
func LoadPurges(ctx context.Context, state PurgeState) (*Purges, error) {
	p := &Purges{state: state, wake: make(chan struct{}, 1), asked: map[string]time.Time{}, clean: map[string]bool{}, passed: make(chan struct{})}
	v, ok, err := state.Setting(ctx, purgesKey)
	if err != nil {
		return nil, err
	}
	if ok {
		if err := json.Unmarshal([]byte(v), &p.asked); err != nil {
			return nil, fmt.Errorf("the setting %s: %w", purgesKey, err)
		}
	}
	return p, nil
}

// Add asks for the lines of a Data Source to be deleted. It must have stopped collecting.
func (p *Purges) Add(ctx context.Context, source string, now time.Time) error {
	if source == "" || source == FlowmonSource {
		return errors.New("logstore: only a Data Source's lines can be purged")
	}
	p.mu.Lock()
	next := maps.Clone(p.asked)
	next[source] = now.UTC()
	err := p.save(ctx, next)
	if err == nil {
		delete(p.clean, source)
	}
	p.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

// Wait waits until the source's lines were deleted, or ctx ends, and says whether they were.
func (p *Purges) Wait(ctx context.Context, source string) bool {
	for {
		p.mu.Lock()
		_, pending := p.asked[source]
		done, passed := p.clean[source] || !pending, p.passed
		p.mu.Unlock()
		if done {
			return true
		}
		select {
		case <-passed:
		case <-ctx.Done():
			return false
		}
	}
}

// save stores next and takes it over. p.mu is held.
func (p *Purges) save(ctx context.Context, next map[string]time.Time) error {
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

// run deletes the lines of every Data Source asked for. A purge ends once there was nothing
// left to delete purgeSettle after it was asked.
func (p *Purges) run(ctx context.Context, e SourcePruner, now time.Time, deleted func(source string, lines int64)) error {
	p.mu.Lock()
	asked := maps.Clone(p.asked)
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
	for source, at := range asked {
		n, err := e.PruneSource(ctx, source, now.Add(purgeAhead))
		if n > 0 {
			deleted(source, n)
		}
		if err != nil {
			errs = append(errs, err)
			if errors.Is(err, ErrPruneQueued) {
				continue // took no time, so the others get their turn
			}
			break
		}
		p.mu.Lock()
		// Asked again meanwhile: the next pass is for that.
		if p.asked[source].Equal(at) {
			p.clean[source] = true
			if n == 0 && now.Sub(at) >= purgeSettle {
				next := maps.Clone(p.asked)
				delete(next, source)
				if err := p.save(ctx, next); err != nil {
					errs = append(errs, err)
				} else {
					delete(p.clean, source)
				}
			}
		}
		p.mu.Unlock()
	}
	return errors.Join(errs...)
}
