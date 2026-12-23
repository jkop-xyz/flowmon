package logstore

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/semaphore"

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

	// Lock order: appendMu, then the Gate (Append), and mu only briefly and last. DropDay and
	// DeleteLines take the Gate and never appendMu, so the Gate's HoldAll, which waits for
	// writes to finish, can't wait on a lock a write waits on. They learn that a day is
	// being copied from the atomic copy, not from appendMu.
	//
	// appendMu lets one Append at a time write, and guards the contents of the copy. The
	// mover takes it for the moment it counts a day to cut it.
	//
	// It is a semaphore, whose wait ends with a context: an Append can take a minute.
	appendMu *semaphore.Weighted
	// copy is the day being copied, if one is. Set and cleared by the mover; read by
	// anyone.
	copy atomic.Pointer[dayCopy]

	// unsettled is the batch the active engine may have stored without saying so, until the
	// Queue's next try settles it.
	unsettled atomic.Pointer[unsettledBatch]
	// failingSince is when the active engine last gave no answer, or began to answer with
	// errors; zero while it works. appendMu guards it.
	failingSince time.Time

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

// maxBuffered is the most lines kept at once for a day being copied, for the new engine:
// those not written to it yet. The import fills it; once the day is in, rounds of writes
// empty it while lines go on arriving. More than that waiting fails the copy, which then
// starts again.
var maxBuffered = 500_000

// ErrCopyBuffer means more lines arrived in a day while it was copied than are kept for the
// new engine, so the copy is repeated.
var ErrCopyBuffer = errors.New("logstore: too many lines arrived while the day was copied")

var routerCursor = regexp.MustCompile(`^[a-z]+\.[0-9]+:`)

// ErrStaleCursor means a Search or Tail cursor was made before the Log Store switched
// engines, or restarted without the newest lines. It is a bad cursor; the client starts the search or the tail again.
var ErrStaleCursor = fmt.Errorf("%w: the Log Store has changed; start again", ErrBadCursor)

var (
	_ Engine      = (*Router)(nil)
	_ LineDeleter = (*Router)(nil)
	_ Settler     = (*Router)(nil)
)

// NewRouter serves from active. logger may be nil.
func NewRouter(active Engine, logger *slog.Logger) *Router {
	if logger == nil {
		logger = slog.Default()
	}
	return &Router{active: active, logger: logger, appendMu: semaphore.NewWeighted(1)}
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

// BeginDual starts writing new lines to target too, taking gate around each write. An
// Append under way when the target was set doesn't write to it, so BeginDual returns once
// that has ended, or with the error of ctx when ctx ends first.
func (r *Router) BeginDual(ctx context.Context, target Engine, gate *storemove.Gate) error {
	r.mu.Lock()
	r.target, r.gate = target, gate
	r.down.Store(0)
	r.mu.Unlock()
	if err := r.appendMu.Acquire(ctx, 1); err != nil {
		return err
	}
	r.appendMu.Release(1)
	return nil
}

// CancelDual stops writing to the engine from BeginDual.
func (r *Router) CancelDual() {
	r.mu.Lock()
	r.target, r.gate = nil, nil
	r.mu.Unlock()
	r.copy.Store(nil)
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

// Append stores the batch in the active engine and, during a move, in the new one. One
// Append at a time, always: the mover cuts a day between two of them, and one that had
// already looked at whether a move is going on would write on the wrong side of the cut.
//
// When the active engine fails, the new one is not written to, so the Queue's next try is
// an ordinary Append to whichever engines there are by then.
func (r *Router) Append(ctx context.Context, batch []LogLine) error {
	if err := r.appendMu.Acquire(ctx, 1); err != nil {
		return err
	}
	defer r.appendMu.Release(1)
	active, target, gate := r.targets()
	if target != nil {
		done := gate.Write()
		defer done()
		// One that waited for a hold on writes may have been let go after the switch, when what
		// was the new engine is the only one.
		active, target, _ = r.targets()
	}
	err := active.Append(ctx, batch)
	r.settle(batch, BatchID(ctx), err)
	if err == nil && target != nil {
		r.writeTarget(target, batch)
	}
	return err
}

// unsettledBatch is the days of a batch that may have been stored, and the failingSince of
// its last try.
type unsettledBatch struct {
	id    string
	days  []time.Time
	since time.Time
}

// settleWait is how long an unsettled batch keeps a move from switching, counted from the
// last try that got no answer: the first one after an outage normally settles it. An engine
// that answers but stays broken can still be moved away from; the batch may then be stored
// twice.
var settleWait = 5 * time.Minute

// settle notes whether the active engine may have stored batch although the Append failed.
// A later failure leaves that open. A success ends it, and so does the Queue going on with
// other lines, which it does once it knows what was stored. appendMu is held.
func (r *Router) settle(batch []LogLine, id string, err error) {
	if err == nil {
		r.unsettled.Store(nil)
		r.failingSince = time.Time{}
		return
	}
	if r.failingSince.IsZero() || errors.Is(err, ErrNoAnswer) {
		r.failingSince = time.Now()
	}
	u := r.unsettled.Load()
	if u != nil && u.id != id {
		u = nil
	}
	switch {
	case u != nil:
		r.unsettled.Store(&unsettledBatch{id: id, days: u.days, since: r.failingSince})
	case errors.Is(err, ErrMaybeStored):
		u = &unsettledBatch{id: id, since: r.failingSince}
		for _, l := range batch {
			if d := Day(l.Time); !slices.Contains(u.days, d) {
				u.days = append(u.days, d)
			}
		}
		r.unsettled.Store(u)
	default:
		r.unsettled.Store(nil)
	}
}

// StoredDays asks the active engine (Settler).
func (r *Router) StoredDays(ctx context.Context, batchID string) ([]time.Time, error) {
	if s, ok := r.read().(Settler); ok {
		return s.StoredDays(ctx, batchID)
	}
	return nil, errors.New("logstore: the engine can't tell what it stored of a batch")
}

// dayCopy is a day being copied. While it is, nothing is written to the new engine, which
// is busy with the import: every batch is written to the old engine at once and kept here,
// in the order it arrived, for the new engine once the day is in. lines counts the lines
// kept that are not written to the new engine yet. appendMu guards it.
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
	if c := r.copy.Load(); c != nil {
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
	if err := r.appendMu.Acquire(ctx, 1); err != nil {
		return 0, err
	}
	held, cancel := context.WithTimeout(ctx, storemove.HoldLimit)
	n0, err := from.CountDay(held, day)
	cancel()
	if err != nil {
		r.appendMu.Release(1)
		return 0, err
	}
	c := &dayCopy{day: day}
	r.copy.Store(c)
	r.appendMu.Release(1)
	defer r.copy.CompareAndSwap(c, nil)

	n, err := to.ImportDay(ctx, day, from.ExportDay(ctx, day))
	if err != nil {
		return 0, fmt.Errorf("copying a day of logs: %w", err)
	}

	// The kept batches whose lines of the day the export already holds: those lines are
	// dropped from them, since they are in the new engine.
	if err := r.appendMu.Acquire(ctx, 1); err != nil {
		return 0, err
	}
	if c.overflow {
		r.appendMu.Release(1)
		return 0, ErrCopyBuffer
	}
	extra, inExport, acc := n-n0, 0, int64(0)
	for acc < extra && inExport < len(c.batches) {
		acc += int64(c.batches[inExport].inDay)
		inExport++
	}
	if acc != extra {
		r.appendMu.Release(1)
		return 0, fmt.Errorf("copying a day of logs: the copy holds %d lines of the day and the old engine held %d when it was cut, which is not a whole number of writes", n, n0)
	}
	for i := 0; i < inExport; i++ {
		k := &c.batches[i]
		var rest []LogLine
		for _, l := range k.lines {
			if !Day(l.Time).Equal(day) {
				rest = append(rest, l)
			}
		}
		c.lines -= len(k.lines) - len(rest)
		k.lines, k.inDay = rest, 0
	}
	r.appendMu.Release(1)

	// Write what was kept in rounds, without holding Appends, until a short tail is left;
	// that is written under appendMu so nothing can slip in after it. Each round empties
	// the buffer, so what waits is only what arrived during that round.
	const tail = 2000
	for {
		if err := r.appendMu.Acquire(ctx, 1); err != nil {
			return 0, err
		}
		if c.overflow {
			r.appendMu.Release(1)
			return 0, ErrCopyBuffer
		}
		rest, lines := c.batches, c.lines
		c.batches, c.lines = nil, 0
		if lines <= tail {
			r.copy.Store(nil)
			n, err = r.writeKept(ctx, to, rest, n)
			r.appendMu.Release(1)
			if err != nil {
				return 0, fmt.Errorf("writing what arrived while the day was copied: %w", err)
			}
			return n, nil
		}
		r.appendMu.Release(1)
		if n, err = r.writeKept(ctx, to, rest, n); err != nil {
			return 0, fmt.Errorf("writing what arrived while the day was copied: %w", err)
		}
	}
}

// writeKept writes kept batches to the new engine in a few big writes, in order, and
// returns n plus the lines of the day it wrote. Lines of the day the copy already holds
// were taken out of the batches.
func (r *Router) writeKept(ctx context.Context, to Engine, kept []keptBatch, n int64) (int64, error) {
	var lines []LogLine
	for _, k := range kept {
		lines = append(lines, k.lines...)
		n += int64(k.inDay)
	}
	for len(lines) > 0 {
		chunk := lines[:fit(lines, 5000, 8<<20)]
		lines = lines[len(chunk):]
		// A write that fails leaves a gap, so the failure fails the copy.
		wctx, cancel := context.WithTimeout(ctx, 4*targetTimeout)
		err := to.Append(wctx, chunk)
		cancel()
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// cursorOf is a cursor for the engine: with the engine and the switch count in front, or
// the inner cursor of a cursor that has the current ones in front. A cursor of an earlier
// engine or switch is stale. Cursors with nothing in front are the engine's own.
func (r *Router) cursorOf(after Cursor) (eng Engine, prefix string, inner Cursor, err error) {
	r.mu.RLock()
	eng, gen := r.active, r.gen
	r.mu.RUnlock()
	prefix = fmt.Sprintf("%s.%d:", eng.Name(), gen)
	if rest, ok := strings.CutPrefix(string(after), prefix); ok {
		return eng, prefix, Cursor(rest), nil
	}
	if routerCursor.MatchString(string(after)) {
		return eng, prefix, "", ErrStaleCursor
	}
	return eng, prefix, after, nil
}

// Search follows the active engine. Its cursors carry the engine and how many times the
// Log Store has switched, so a cursor from before a switch, which the new engine would
// read as a place in its own ids, fails with ErrStaleCursor instead of repeating or
// skipping lines.
func (r *Router) Search(ctx context.Context, f Filter, page Cursor) (Page, error) {
	eng, prefix, inner, err := r.cursorOf(page)
	if err != nil {
		return Page{}, err
	}
	p, err := eng.Search(ctx, f, inner)
	if err != nil {
		return p, err
	}
	if p.Next != "" {
		p.Next = Cursor(prefix) + p.Next
	}
	return p, nil
}

// Tail follows the active engine, with cursors like Search's.
func (r *Router) Tail(ctx context.Context, f Filter, after Cursor) (TailPage, error) {
	eng, prefix, inner, err := r.cursorOf(after)
	if err != nil {
		return TailPage{}, err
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

func (r *Router) DaySources(ctx context.Context, day time.Time) (map[string]SourceUse, error) {
	return r.read().DaySources(ctx, day)
}
func (r *Router) ExportDay(ctx context.Context, day time.Time) iter.Seq2[LogLine, error] {
	return r.read().ExportDay(ctx, day)
}
func (r *Router) Disk(ctx context.Context) (Disk, error) { return r.read().Disk(ctx) }

// ImportDay replaces the day on the active engine.
func (r *Router) ImportDay(ctx context.Context, day time.Time, lines iter.Seq2[LogLine, error]) (int64, error) {
	return r.read().ImportDay(ctx, day, lines)
}

// copying reports whether a day is being copied.
func (r *Router) copying() bool { return r.copy.Load() != nil }

// DropDay drops the day on the active engine and, during a move, on the new one too, so
// retention doesn't leave a day behind that the counts would then disagree on. While a day
// is copied the new engine is busy importing and the drop is left to the mover's count
// check, which finds the day on one side only and copies it again.
func (r *Router) DropDay(ctx context.Context, day time.Time) error {
	active, target, gate := r.targets()
	if target == nil {
		return active.DropDay(ctx, day)
	}
	done := gate.Write()
	defer done()
	// The switch may have come while this waited.
	active, target, _ = r.targets()
	if err := active.DropDay(ctx, day); err != nil || target == nil {
		return err
	}
	if r.copying() || time.Now().UnixNano() < r.down.Load() {
		return nil
	}
	tctx, cancel := context.WithTimeout(context.Background(), targetTimeout)
	defer cancel()
	if err := target.DropDay(tctx, day); err != nil {
		r.warn(err, 0)
	}
	return nil
}

// DeleteLines deletes on the active engine and, during a move, on the new one, except while a
// day is copied (see DropDay): the days it left differ then, and the mover copies them again.
func (r *Router) DeleteLines(ctx context.Context, f Filter) (int64, error) {
	active, target, gate := r.targets()
	if target != nil {
		// No switch comes before both engines have deleted, or the counts show that one hasn't.
		done := gate.Write()
		defer done()
		active, target, _ = r.targets()
	}
	d, ok := active.(LineDeleter)
	if !ok {
		return 0, nil
	}
	n, err := d.DeleteLines(ctx, f)
	if td, ok := target.(LineDeleter); ok && err == nil && !r.copying() && time.Now().UnixNano() >= r.down.Load() {
		tctx, cancel := context.WithTimeout(context.Background(), targetTimeout)
		defer cancel()
		if _, terr := td.DeleteLines(tctx, f); terr != nil {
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

var (
	_ storemove.Subject = MoveSubject{}
	_ storemove.Staler  = MoveSubject{}
)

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
func (s MoveSubject) BeginDual(ctx context.Context, to storemove.Side, gate *storemove.Gate) error {
	return s.Router.BeginDual(ctx, to.(Engine), gate)
}
func (s MoveSubject) CancelDual() { s.Router.CancelDual() }

// TakeStale is the days of a batch the old engine may have stored although its answer never
// came. A switch now could take the batch to the new engine as a part of the day, and the
// Queue's next try would then store it there again, so the days count as not copied until
// that try has been made.
func (s MoveSubject) TakeStale() []time.Time {
	if u := s.Router.unsettled.Load(); u != nil && time.Since(u.since) < settleWait {
		return u.days
	}
	return nil
}
func (s MoveSubject) Promote() storemove.Side {
	if old := s.Router.Promote(); old != nil {
		return old
	}
	return nil
}
