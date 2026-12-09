package logstore

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// Router is the Engine the rest of Flowmon holds. It serves every operation from the
// active engine, so moving the Log Store to another engine (ADR 0010, #225) switches
// all readers and writers at once without anyone being handed a new Engine.
//
// While a move is going on, Append also writes to the new engine. That write has a short
// time limit of its own, and after a failure the new engine is left alone for a while, so
// a new engine that went dark never slows the old one: the lines are safe in the old
// engine and the mover's count checks find the gap and copy the day again.
type Router struct {
	logger *slog.Logger

	mu     sync.RWMutex
	active Engine
	target Engine
	gate   *storemove.Gate
	// gen counts the switches, so a Tail cursor from before one is told apart.
	gen uint64

	// appendMu lets one Append at a time write, and guards copy. The mover takes it for
	// the moment it counts a day to cut it.
	appendMu sync.Mutex
	copy     *dayCopy

	// down is when the new engine may be tried again, in nanoseconds since the Unix epoch.
	down atomic.Int64
	// warned limits the log of a failing new engine to one line a minute.
	warnMu sync.Mutex
	warned time.Time
}

// How the new engine is written to during a move.
var (
	// targetTimeout is how long one write to the new engine may take.
	targetTimeout = 2 * time.Second
	// targetBackoff is how long the new engine is left alone after a write to it failed.
	targetBackoff = 30 * time.Second
)

// maxBuffered is the most lines kept for a day being copied, for the new engine. More than
// that arriving while one day is copied fails the copy, which then starts again.
const maxBuffered = 500_000

// ErrCopyBuffer means more lines arrived in a day while it was copied than are kept for the
// new engine, so the copy is repeated.
var ErrCopyBuffer = errors.New("logstore: too many lines arrived while the day was copied")

var routerCursor = regexp.MustCompile(`^[a-z]+\.[0-9]+:`)

// ErrStaleCursor means a Tail cursor was made before the Log Store switched engines. The
// client starts the tail again.
var ErrStaleCursor = errors.New("logstore: the Log Store switched engines; start the tail again")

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
	r.gen++
	return old
}

// Active is the engine that serves now.
func (r *Router) Active() Engine { return r.read() }

// BeginDual starts writing new lines to target too, taking gate around each write.
func (r *Router) BeginDual(target Engine, gate *storemove.Gate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.target, r.gate = target, gate
	r.down.Store(0)
}

// CancelDual stops writing to the engine from BeginDual.
func (r *Router) CancelDual() {
	r.mu.Lock()
	r.target, r.gate = nil, nil
	r.mu.Unlock()
	r.appendMu.Lock()
	r.copy = nil
	r.appendMu.Unlock()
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
	r.gen++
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

func (r *Router) targets() (active, target Engine, gate *storemove.Gate) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active, r.target, r.gate
}

// Append stores the batch in the active engine and, during a move, in the new one.
func (r *Router) Append(ctx context.Context, batch []LogLine) error {
	active, target, gate := r.targets()
	if target == nil {
		return active.Append(ctx, batch)
	}
	done := gate.Write()
	defer done()
	r.appendMu.Lock()
	defer r.appendMu.Unlock()
	// The move may have switched, or been cancelled, while this waited.
	active, target, _ = r.targets()
	if err := active.Append(ctx, batch); err != nil {
		return err
	}
	if target != nil {
		r.writeTarget(target, batch)
	}
	return nil
}

// dayCopy is a day being copied. While it is, nothing is written to the new engine, which
// is busy with the import: every batch is written to the old engine at once and kept here,
// in the order it arrived, for the new engine once the day is in. appendMu guards it.
type dayCopy struct {
	day      time.Time
	batches  []keptBatch
	lines    int
	overflow bool
}

// keptBatch is a batch written to the old engine, and how many of its lines are of the day
// being copied.
type keptBatch struct {
	lines []LogLine
	inDay int
}

// writeTarget writes a batch to the new engine, or keeps it while a day is being copied.
// appendMu is held.
func (r *Router) writeTarget(target Engine, batch []LogLine) {
	if c := r.copy; c != nil {
		if c.overflow {
			return
		}
		k := keptBatch{lines: batch}
		for _, l := range batch {
			if Day(l.Time).Equal(c.day) {
				k.inDay++
			}
		}
		if c.lines += len(batch); c.lines > maxBuffered {
			c.overflow, c.batches = true, nil
			return
		}
		c.batches = append(c.batches, k)
		return
	}
	if err := r.appendTarget(target, batch); err != nil {
		r.warn(err, len(batch))
	}
}

// appendTarget writes to the new engine within its time limit, and leaves the engine alone
// for a while when that fails.
func (r *Router) appendTarget(target Engine, batch []LogLine) error {
	if time.Now().UnixNano() < r.down.Load() {
		return errTargetBackoff
	}
	ctx, cancel := context.WithTimeout(context.Background(), targetTimeout)
	defer cancel()
	if err := target.Append(ctx, batch); err != nil {
		r.down.Store(time.Now().Add(targetBackoff).UnixNano())
		return err
	}
	return nil
}

var errTargetBackoff = errors.New("logstore: the new engine failed a moment ago and is left alone for now")

func (r *Router) warn(err error, lines int) {
	if errors.Is(err, errTargetBackoff) {
		return
	}
	r.warnMu.Lock()
	defer r.warnMu.Unlock()
	if time.Since(r.warned) < time.Minute {
		return
	}
	r.warned = time.Now()
	r.logger.Warn("writing logs to the new engine failed; they are in the old one and the move copies the day again", "lines", lines, "err", err)
}

// copyDay replaces day on to with day on from, while Appends go on without waiting.
//
// The cut: under appendMu, between two Appends, the day is counted on from (n0) and from
// then on every batch is kept for to instead of written. ImportDay then replaces the day on
// to with an export of from, read after the cut: it holds the n0 lines and some of the
// day's lines that arrived since, a whole number of the kept batches, because an Append is
// one atomic write per day and they follow one another. So the export's size says how many
// kept batches it holds of the day, and everything else kept is written to to afterwards,
// in order. If the size doesn't land on a batch, the copy fails and is repeated.
func (r *Router) copyDay(ctx context.Context, from, to Engine, day time.Time) (int64, error) {
	day = Day(day)
	r.appendMu.Lock()
	n0, err := from.CountDay(ctx, day)
	if err != nil {
		r.appendMu.Unlock()
		return 0, err
	}
	c := &dayCopy{day: day}
	r.copy = c
	r.appendMu.Unlock()
	defer func() {
		r.appendMu.Lock()
		if r.copy == c {
			r.copy = nil
		}
		r.appendMu.Unlock()
	}()

	n, err := to.ImportDay(ctx, day, from.ExportDay(ctx, day))
	if err != nil {
		return 0, fmt.Errorf("copying a day of logs: %w", err)
	}

	// The kept batches whose lines of the day the export already holds.
	r.appendMu.Lock()
	extra, inExport := n-n0, 0
	acc := int64(0)
	for !c.overflow && acc < extra && inExport < len(c.batches) {
		acc += int64(c.batches[inExport].inDay)
		inExport++
	}
	if c.overflow {
		r.appendMu.Unlock()
		return 0, ErrCopyBuffer
	}
	if acc != extra {
		r.appendMu.Unlock()
		return 0, fmt.Errorf("copying a day of logs: the copy holds %d lines of the day and the old engine held %d when it was cut, which is not a whole number of writes", n, n0)
	}
	r.appendMu.Unlock()

	// Write what was kept without holding Appends, until a short tail is left; that is
	// written under appendMu so nothing can slip in after it.
	const tail = 2000
	next := 0
	for {
		r.appendMu.Lock()
		if c.overflow {
			r.appendMu.Unlock()
			return 0, ErrCopyBuffer
		}
		rest := c.batches[next:]
		lines := 0
		for _, b := range rest {
			lines += len(b.lines)
		}
		final := lines <= tail
		first := next
		next = len(c.batches)
		if final {
			r.copy = nil
			n, err = r.writeKept(to, rest, first, inExport, c.day, n)
			r.appendMu.Unlock()
			if err != nil {
				return 0, fmt.Errorf("writing what arrived while the day was copied: %w", err)
			}
			return n, nil
		}
		r.appendMu.Unlock()
		if n, err = r.writeKept(to, rest, first, inExport, c.day, n); err != nil {
			return 0, fmt.Errorf("writing what arrived while the day was copied: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
}

// writeKept writes kept batches to the new engine, the first of them being number first.
// Batches before inExport have their lines of day in the copy already, so only the rest of
// their lines are written. It returns n plus the lines of day it wrote.
func (r *Router) writeKept(to Engine, kept []keptBatch, first, inExport int, day time.Time, n int64) (int64, error) {
	var lines []LogLine
	for i, k := range kept {
		if first+i < inExport {
			for _, l := range k.lines {
				if !Day(l.Time).Equal(day) {
					lines = append(lines, l)
				}
			}
			continue
		}
		lines = append(lines, k.lines...)
		n += int64(k.inDay)
	}
	// In a few big writes, in order: one per kept batch would be slow enough to matter.
	for len(lines) > 0 {
		chunk := lines[:min(len(lines), 5000)]
		lines = lines[len(chunk):]
		// A write that fails leaves a gap, so the failure fails the copy.
		ctx, cancel := context.WithTimeout(context.Background(), 4*targetTimeout)
		err := to.Append(ctx, chunk)
		cancel()
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func (r *Router) Search(ctx context.Context, f Filter, page Cursor) (Page, error) {
	return r.read().Search(ctx, f, page)
}

// Tail follows the active engine. Its cursors carry the engine and how many times the Log
// Store has switched, so a cursor from before a switch, which means nothing to the new
// engine, fails with ErrStaleCursor instead of replaying or skipping lines.
func (r *Router) Tail(ctx context.Context, f Filter, after Cursor) (TailPage, error) {
	r.mu.RLock()
	eng, gen := r.active, r.gen
	r.mu.RUnlock()
	prefix := fmt.Sprintf("%s.%d:", eng.Name(), gen)
	inner := after
	if rest, ok := strings.CutPrefix(string(after), prefix); ok {
		inner = Cursor(rest)
	} else if routerCursor.MatchString(string(after)) {
		return TailPage{}, ErrStaleCursor
	}
	p, err := eng.Tail(ctx, f, inner)
	if err != nil {
		return p, err
	}
	p.Next = Cursor(prefix) + p.Next
	return p, nil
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
	active, target, gate := r.targets()
	if target == nil {
		return active.DropDay(ctx, day)
	}
	done := gate.Write()
	defer done()
	if err := active.DropDay(ctx, day); err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(context.Background(), targetTimeout)
	defer cancel()
	if time.Now().UnixNano() < r.down.Load() {
		return nil
	}
	if err := target.DropDay(tctx, day); err != nil {
		r.down.Store(time.Now().Add(targetBackoff).UnixNano())
		r.warn(err, 0)
	}
	return nil
}

// PruneSource prunes the active engine and, during a move, the new one.
func (r *Router) PruneSource(ctx context.Context, source string, cutoff time.Time) (int64, error) {
	active, target, _ := r.targets()
	p, ok := active.(SourcePruner)
	if !ok {
		return 0, nil
	}
	n, err := p.PruneSource(ctx, source, cutoff)
	if tp, ok := target.(SourcePruner); ok && err == nil && time.Now().UnixNano() >= r.down.Load() {
		tctx, cancel := context.WithTimeout(context.Background(), targetTimeout)
		defer cancel()
		if _, terr := tp.PruneSource(tctx, source, cutoff); terr != nil {
			r.down.Store(time.Now().Add(targetBackoff).UnixNano())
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

// CopyDay is ExportDay into ImportDay, with the writes that arrive meanwhile kept (Router.copyDay).
func (s MoveSubject) CopyDay(ctx context.Context, from, to storemove.Side, day time.Time) (int64, error) {
	return s.Router.copyDay(ctx, from.(Engine), to.(Engine), day)
}
func (s MoveSubject) BeginDual(to storemove.Side, gate *storemove.Gate) {
	s.Router.BeginDual(to.(Engine), gate)
}
func (s MoveSubject) CancelDual() { s.Router.CancelDual() }
func (s MoveSubject) Promote() storemove.Side {
	if old := s.Router.Promote(); old != nil {
		return old
	}
	return nil
}
