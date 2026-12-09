package logstore

import (
	"context"
	"fmt"
	"iter"
	"log/slog"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// Router is the Engine the rest of Flowmon holds. It serves every operation from the
// active engine, so moving the Log Store to another engine (ADR 0010, #225) switches
// all readers and writers at once without anyone being handed a new Engine.
//
// While a move is going on, Append also writes to the new engine, under the mover's Gate.
// A failed write to the new engine is logged and does not fail the append: the lines are
// safe in the old engine, and the mover copies the day again when the counts differ.
type Router struct {
	logger *slog.Logger

	mu     sync.RWMutex
	active Engine
	target Engine
	gate   *storemove.Gate

	// warned limits the log of a failing new engine to one line a minute.
	warnMu sync.Mutex
	warned time.Time
}

var (
	_ Engine       = (*Router)(nil)
	_ SourcePruner = (*Router)(nil)
)

// NewRouter serves from active. logger may be nil.
func NewRouter(active Engine, logger *slog.Logger) *Router {
	if logger == nil {
		logger = slog.Default()
	}
	return &Router{active: active, logger: logger}
}

func (r *Router) read() Engine {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active
}

// SetActive replaces the engine that serves reads and writes, for a Log Store that
// could not be opened at start and has been opened since. It returns the engine it replaced.
func (r *Router) SetActive(e Engine) Engine {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.active
	r.active = e
	return old
}

// Active is the engine that serves now.
func (r *Router) Active() Engine { return r.read() }

// BeginDual starts writing new lines to target too, taking gate around each write.
func (r *Router) BeginDual(target Engine, gate *storemove.Gate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.target, r.gate = target, gate
}

// Promote makes the engine from BeginDual the one that serves, stops writing to the old
// one and returns it. With no move going on it returns nil.
func (r *Router) Promote() Engine {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.target == nil {
		return nil
	}
	old := r.active
	r.active, r.target, r.gate = r.target, nil, nil
	return old
}

// Name is the active engine's.
func (r *Router) Name() string { return r.read().Name() }

// Unavailable is why the active engine can't be used, when it can't; nil otherwise. A
// Queue refuses batches while it isn't nil.
func (r *Router) Unavailable() error {
	if u, ok := r.read().(interface{ Unavailable() error }); ok {
		return u.Unavailable()
	}
	return nil
}

// Append stores the batch in the active engine and, during a move, in the new one.
func (r *Router) Append(ctx context.Context, batch []LogLine) error {
	r.mu.RLock()
	active, target, gate := r.active, r.target, r.gate
	r.mu.RUnlock()
	if target == nil {
		return active.Append(ctx, batch)
	}
	days := make([]time.Time, 0, 2)
	for _, l := range batch {
		days = append(days, Day(l.Time))
	}
	done := gate.Write(days)
	defer done()
	// The move may have switched while this write waited at the gate.
	r.mu.RLock()
	active, target = r.active, r.target
	r.mu.RUnlock()
	if err := active.Append(ctx, batch); err != nil {
		return err
	}
	if target != nil {
		if err := target.Append(ctx, batch); err != nil {
			r.warn(err, len(batch))
		}
	}
	return nil
}

func (r *Router) warn(err error, lines int) {
	r.warnMu.Lock()
	defer r.warnMu.Unlock()
	if time.Since(r.warned) < time.Minute {
		return
	}
	r.warned = time.Now()
	r.logger.Warn("writing logs to the new engine failed; they are in the old one and the move copies the day again", "lines", lines, "err", err)
}

func (r *Router) Search(ctx context.Context, f Filter, page Cursor) (Page, error) {
	return r.read().Search(ctx, f, page)
}
func (r *Router) Tail(ctx context.Context, f Filter, after Cursor) (TailPage, error) {
	return r.read().Tail(ctx, f, after)
}
func (r *Router) Session(ctx context.Context, spanID string) ([]LogLine, error) {
	return r.read().Session(ctx, spanID)
}
func (r *Router) Count(ctx context.Context, f Filter, bucket time.Duration) ([]Bucket, error) {
	return r.read().Count(ctx, f, bucket)
}
func (r *Router) CountBy(ctx context.Context, f Filter, by Group, bucket time.Duration) ([]GroupCount, error) {
	return r.read().CountBy(ctx, f, by, bucket)
}
func (r *Router) TopBy(ctx context.Context, f Filter, by Group, moreThan int64, limit int) (Top, error) {
	return r.read().TopBy(ctx, f, by, moreThan, limit)
}
func (r *Router) Facets(ctx context.Context, f Filter, perFacet int) (Facets, error) {
	return r.read().Facets(ctx, f, perFacet)
}
func (r *Router) Days(ctx context.Context) ([]time.Time, error) { return r.read().Days(ctx) }
func (r *Router) CountDay(ctx context.Context, day time.Time) (int64, error) {
	return r.read().CountDay(ctx, day)
}
func (r *Router) ExportDay(ctx context.Context, day time.Time) iter.Seq2[LogLine, error] {
	return r.read().ExportDay(ctx, day)
}
func (r *Router) Disk(ctx context.Context) (Disk, error) { return r.read().Disk(ctx) }

// ImportDay replaces the day on the active engine.
func (r *Router) ImportDay(ctx context.Context, day time.Time, lines iter.Seq2[LogLine, error]) (int64, error) {
	return r.read().ImportDay(ctx, day, lines)
}

// DropDay drops the day on the active engine and, during a move, on the new one too, so
// retention doesn't leave a day behind that the counts would then disagree on.
func (r *Router) DropDay(ctx context.Context, day time.Time) error {
	r.mu.RLock()
	active, target, gate := r.active, r.target, r.gate
	r.mu.RUnlock()
	if target == nil {
		return active.DropDay(ctx, day)
	}
	done := gate.Write([]time.Time{day})
	defer done()
	if err := active.DropDay(ctx, day); err != nil {
		return err
	}
	if err := target.DropDay(ctx, day); err != nil {
		r.warn(err, 0)
	}
	return nil
}

// PruneSource prunes the active engine and, during a move, the new one.
func (r *Router) PruneSource(ctx context.Context, source string, cutoff time.Time) (int64, error) {
	r.mu.RLock()
	active, target := r.active, r.target
	r.mu.RUnlock()
	p, ok := active.(SourcePruner)
	if !ok {
		return 0, nil
	}
	n, err := p.PruneSource(ctx, source, cutoff)
	if tp, ok := target.(SourcePruner); ok && err == nil {
		if _, terr := tp.PruneSource(ctx, source, cutoff); terr != nil {
			r.warn(terr, 0)
		}
	}
	return n, err
}

// Close closes the active engine.
func (r *Router) Close() error { return r.read().Close() }

// MoveSubject adapts a Router to the mover, so the Log Store can move between engines.
type MoveSubject struct {
	Router *Router
	// Opener opens the engine with the given ID (storemove.Builtin or a connection's).
	Opener func(ctx context.Context, id string) (Engine, error)
	// Remover frees what is left of the engine with id once its days are dropped.
	Remover func(ctx context.Context, id string) error
}

var _ storemove.Subject = MoveSubject{}

func (s MoveSubject) Open(ctx context.Context, id string) (storemove.Side, error) {
	e, err := s.Opener(ctx, id)
	if err != nil {
		// Not e itself: an engine package's Open returns a nil pointer, which would make
		// a non-nil Side.
		return nil, err
	}
	return e, nil
}
func (s MoveSubject) Active() storemove.Side { return s.Router.Active() }

// CopyDay is ExportDay into ImportDay.
func (s MoveSubject) CopyDay(ctx context.Context, from, to storemove.Side, day time.Time) (int64, error) {
	src, dst := from.(Engine), to.(Engine)
	n, err := dst.ImportDay(ctx, day, src.ExportDay(ctx, day))
	if err != nil {
		return 0, fmt.Errorf("copying a day of logs: %w", err)
	}
	return n, nil
}
func (s MoveSubject) BeginDual(to storemove.Side, gate *storemove.Gate) {
	s.Router.BeginDual(to.(Engine), gate)
}
func (s MoveSubject) Promote() storemove.Side { return s.Router.Promote() }
func (s MoveSubject) Discard(ctx context.Context, id string) error {
	if s.Remover == nil {
		return nil
	}
	return s.Remover(ctx, id)
}
