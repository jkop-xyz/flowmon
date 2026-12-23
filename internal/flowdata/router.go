package flowdata

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/series"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

//go:generate go run ./gen

// Router is the Store the rest of Flowmon holds. It serves every call from the active
// engine, so moving Flow Data to another engine (ADR 0010, #235) switches all readers and
// writers at once without anyone being handed a new Store.
//
// While a move is going on, every write is also made to the new engine, and what a move
// pauses or refuses is listed below. A write to the new engine has a time limit of its
// own, and after a failure the engine is left alone for a while, so a new engine that
// went dark never slows the old one: the data is safe in the old engine and the mover's
// count checks find the gap and copy the day again.
//
//   - Domain Rollups and Top Remote IPs are not built, on either engine. They are built
//     from raw Flows after the fact, so a build on the old engine would change days that
//     were already copied and the new engine can't repeat it. The copy carries what was
//     built, and the first build after the move catches up from where it stopped.
//   - Reprocessing and ImportDay are refused, since they rewrite days in a way no write to
//     the new engine can follow.
//   - A drop (retention, the size cap) is made on both engines.
type Router struct {
	logger *slog.Logger

	mu     sync.RWMutex
	active *Side
	target *Side
	gate   *storemove.Gate

	// Lock order: opMu, then the Gate (a write), and mu only briefly and last. DropDay and
	// FillDomains take the Gate and never opMu, so the Gate's HoldAll, which waits for
	// writes to finish, can't wait on a lock a write waits on. They learn that a day is
	// being copied from the atomic copy, not from opMu.
	//
	// opMu lets one write at a time run. The mover takes it for the moment it cuts a day. A
	// Write holds it until its batch is stored or given up, tries included, so no day is cut
	// and no engine switched with half a batch in.
	opMu *semaphore.Weighted
	// copy is the day being copied, if one is. Set and cleared by the mover; read by anyone.
	copy atomic.Pointer[dayCopy]

	// stale are the days a write or a build touched that the new engine may not have, which
	// the mover copies again before it switches. quiet says the move isn't copying right
	// now (paused, or waiting), so the builders run on the old engine.
	staleMu sync.Mutex
	stale   map[time.Time]bool
	// touched are the days changed on either engine during a move since the mover last asked
	// (storemove.Toucher). A write notes its days when it begins and, before it lets go of the
	// Gate, when it has ended on both, so with writes held every change is noted. staleMu
	// guards it.
	touched map[time.Time]bool
	quiet   atomic.Bool

	// replacing is held for 1 by each call that rewrites days (ReplaceDay, RewriteDay,
	// ImportDay, RebuildDomainRollups) and for replacingAll for an instant by beginDual, so none
	// is under way when a move starts.
	replacing *semaphore.Weighted
	// buildingTop and buildingDomain are held by the builders (Top Remote IPs, Domain
	// Rollups) while they run, for the same reason. These calls take hours on a big store, so
	// these are semaphores, whose wait ends with a context.
	buildingTop, buildingDomain *semaphore.Weighted

	// down is when the new engine may be tried again, in nanoseconds since the Unix epoch.
	down atomic.Int64
	// warned limits the log of a failing new engine to one line a minute.
	warnMu sync.Mutex
	warned time.Time
	// fillSince is the earliest FillDomains window skipped on the new engine while a day
	// was copied.
	fillMu    sync.Mutex
	fillSince time.Time
	fillName  func(local, remote netip.Addr, start time.Time) string
}

// replacingAll is all of Router.replacing: no call that rewrites days runs beside it.
const replacingAll = math.MaxInt64

// How the new engine is written to during a move.
var (
	// targetTimeout is how long one write to the new engine may take.
	targetTimeout = 5 * time.Second
	// targetBackoff is how long the new engine is left alone after a write to it failed.
	targetBackoff = 30 * time.Second
	// guardLimit is how long a raw day is kept for builders that are behind.
	guardLimit = 48 * time.Hour
	// tailRows is how many kept rows are left for the last round of a copy, which is
	// applied while writes wait.
	tailRows = 10_000
	// outpacedAfter is how long the new engine may go without getting closer to what arrives,
	// while it is given what was kept. It is well above the longest pause of an engine that
	// keeps up: a single write may take 4*targetTimeout.
	outpacedAfter = 3 * time.Minute
)

// ErrMoving is returned for a call that can't be made while Flow Data moves between engines.
var ErrMoving = errors.New("flowdata: Flow Data is being moved to another engine; try again when the move is done")

// errOutpaced means the new engine takes writes no faster than they arrive.
var errOutpaced = errors.New("flowdata: the new engine takes Flows slower than they arrive, so the copy can't catch up; it is tried again")

var (
	_ Store          = (*Router)(nil)
	_ ReprocessStore = (*Router)(nil)
)

// NewRouter serves from active. logger may be nil.
func NewRouter(active *Side, logger *slog.Logger) *Router {
	if logger == nil {
		logger = slog.Default()
	}
	return &Router{active: active, logger: logger, opMu: semaphore.NewWeighted(1),
		replacing: semaphore.NewWeighted(replacingAll), buildingTop: semaphore.NewWeighted(1), buildingDomain: semaphore.NewWeighted(1)}
}

func (r *Router) read() Store {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active.Store
}

// Active is the engine that serves now.
func (r *Router) Active() *Side {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active
}

// SetActive replaces the engine that serves reads and writes, for Flow Data that could not
// be opened at start and has been opened since. It returns the engine it replaced.
func (r *Router) SetActive(s *Side) *Side {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.active
	r.active = s
	return old
}

// Close closes the active engine.
func (r *Router) Close() error { return r.Active().Close() }

// Moving reports whether a move has started writing to a new engine.
func (r *Router) Moving() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.target != nil
}

func (r *Router) targets() (active, target *Side, gate *storemove.Gate) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active, r.target, r.gate
}

// beginDual starts writing to target too, taking gate around each write. What was under way
// when the target was set doesn't write to it, so beginDual returns once all of that has
// ended. A write goes on for as long as the engine is away and a build for hours, so the wait
// ends with ctx too, with its error.
func (r *Router) beginDual(ctx context.Context, target *Side, gate *storemove.Gate) error {
	r.mu.Lock()
	r.target, r.gate = target, gate
	r.mu.Unlock()
	r.down.Store(0)
	if err := drain(ctx, r.opMu, 1); err != nil {
		return err
	}
	if err := drain(ctx, r.replacing, replacingAll); err != nil {
		return err
	}
	return r.drainBuilders(ctx)
}

// drain waits until all n of s are free, or ctx ends, and keeps none.
func drain(ctx context.Context, s *semaphore.Weighted, n int64) error {
	if err := s.Acquire(ctx, n); err != nil {
		return err
	}
	s.Release(n)
	return nil
}

func (r *Router) drainBuilders(ctx context.Context) error {
	if err := drain(ctx, r.buildingTop, 1); err != nil {
		return err
	}
	return drain(ctx, r.buildingDomain, 1)
}

// quietly says whether the move is copying (false) or not, because it is paused or waiting
// (true). While it is not, the builders run on the old engine, and the days they touch are
// copied again. A build that began while it was quiet is let finish before the move goes on,
// unless ctx ends first, which is an error.
func (r *Router) quietly(ctx context.Context, q bool) error {
	r.quiet.Store(q)
	if q {
		return nil
	}
	return r.drainBuilders(ctx)
}

// taint says the new engine may lack what was written to the old one on these days.
func (r *Router) taint(days ...time.Time) {
	if len(days) == 0 {
		return
	}
	r.staleMu.Lock()
	defer r.staleMu.Unlock()
	if r.stale == nil {
		r.stale = map[time.Time]bool{}
	}
	for _, d := range days {
		r.stale[storemove.Day(d)] = true
	}
}

// takeStale returns the days to copy again, and forgets them.
func (r *Router) takeStale() []time.Time {
	r.staleMu.Lock()
	defer r.staleMu.Unlock()
	out := make([]time.Time, 0, len(r.stale))
	for d := range r.stale {
		out = append(out, d)
	}
	r.stale = nil
	return out
}

// touch notes days that a write or a drop changed.
func (r *Router) touch(days ...time.Time) {
	r.staleMu.Lock()
	defer r.staleMu.Unlock()
	if r.touched == nil {
		r.touched = map[time.Time]bool{}
	}
	for _, d := range days {
		r.touched[storemove.Day(d)] = true
	}
}

// takeTouched returns the days changed since the last call.
func (r *Router) takeTouched() []time.Time {
	r.staleMu.Lock()
	defer r.staleMu.Unlock()
	out := slices.Collect(maps.Keys(r.touched))
	r.touched = nil
	return out
}

func (r *Router) cancelDual() {
	r.mu.Lock()
	r.target, r.gate = nil, nil
	r.mu.Unlock()
	r.copy.Store(nil)
	r.quiet.Store(false)
	r.takeStale()
}

// promote makes the target the engine that serves and returns the old one; nil with no move.
func (r *Router) promote() *Side {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.target == nil {
		return nil
	}
	old := r.active
	r.active, r.target, r.gate = r.target, nil, nil
	r.quiet.Store(false)
	return old
}

// flowDays are the days a Flow's rows go to: those of its start and its end.
func flowDays(flows []flow.Flow) []time.Time {
	if len(flows) == 0 {
		return nil
	}
	seen := map[time.Time]bool{SetsDay: true} // ASN Owner names
	for i := range flows {
		seen[storemove.Day(flows[i].Start)] = true
		seen[storemove.Day(flows[i].End)] = true
	}
	return slices.Collect(maps.Keys(seen))
}

// write stores what apply writes in the active engine and, during a move, in the new one.
// One write at a time, always: the mover cuts a day between two of them, and one that had
// already looked at whether a move is going on would write on the wrong side of the cut.
//
// The caller has o's buffers back when it returns.
func (r *Router) write(ctx context.Context, o op) error {
	if err := r.opMu.Acquire(ctx, 1); err != nil {
		return err
	}
	defer r.opMu.Release(1)
	active, target, gate := r.targets()
	if target == nil {
		return o.apply(ctx, active.Store)
	}
	done := gate.Write()
	defer done()
	// A write that waited for a hold on writes may have been let go after the switch, when
	// what was the new engine is the only one.
	if active, target, _ = r.targets(); target == nil {
		return o.apply(ctx, active.Store)
	}
	days := o.days()
	r.touch(days...)
	defer r.touch(days...)
	if err := o.apply(ctx, active.Store); err != nil {
		return err
	}
	r.toTarget(target, o, days)
	return nil
}

// writeSoon is write for all but Flows. A batch of Flows holds its turn for as long as the
// engine is away; these give up after WriteTimeout, because their callers have other work
// to do in the same loop.
func (r *Router) writeSoon(ctx context.Context, o op) error {
	ctx, cancel := context.WithTimeout(ctx, WriteTimeout)
	defer cancel()
	return r.write(ctx, o)
}

// lockOps takes opMu for the mover. It waits for a write under way to end, which takes as
// long as the engine is away, or until ctx ends.
func (r *Router) lockOps(ctx context.Context) error { return r.opMu.Acquire(ctx, 1) }

// Write stores flows. While the engine that has the Flow Data could not be opened yet
// (Unavailable), it waits for it.
func (r *Router) Write(ctx context.Context, flows []flow.Flow) error {
	return KeepTrying(ctx, func(err error) Trouble {
		if errors.Is(err, ErrUnavailable) {
			return Away
		}
		return Refused // the engine did its own trying
	}, func() error { return r.write(ctx, op{Flows: flows}) })
}

func (r *Router) WriteDNS(ctx context.Context, qs []DNSQuery) error {
	return r.writeSoon(ctx, op{DNS: qs})
}

func (r *Router) WriteInterfaceSamples(ctx context.Context, samples []series.InterfaceSample) error {
	return r.writeSoon(ctx, op{Samples: samples})
}

func (r *Router) WriteHealth(ctx context.Context, h series.Health) error {
	return r.writeSoon(ctx, op{Health: &h})
}

func (r *Router) AddSNMPDelta(ctx context.Context, exporter netip.Addr, ifName string, d SNMPHour) error {
	return r.writeSoon(ctx, op{SNMP: &snmpDelta{exporter, ifName, d}})
}

func (r *Router) RecordSeen(ctx context.Context, obs []Seen) error {
	return r.writeSoon(ctx, op{Seen: obs})
}

// dayCopy is a day being copied. While it is, nothing is written to the new engine, which
// is busy replacing the day: every write is made on the old engine at once and kept here,
// in the order it arrived, for the new engine once the day is in.
type dayCopy struct {
	// stop ends what the copy is doing, for one that can't succeed any more.
	stop context.CancelFunc
	// mu guards what follows. It is not opMu, which a write to an engine that is away holds
	// for as long as that lasts: a copy that is cancelled frees its file without waiting for it.
	mu   sync.Mutex
	kept kept
	// failed is why the copy failed. Nothing is kept after that.
	failed error
	// days are the days of every write kept, applied or not, which are copied again when the
	// copy fails.
	days map[time.Time]bool
	// behind is how many rows were kept and aren't on the new engine yet. least is the
	// lowest it has been since the first of them was applied, and leastAt when that was.
	behind, least int
	leastAt       time.Time
}

// keep keeps o, which goes to days, and reports whether the copy answers for it. When it
// has failed already, it doesn't.
func (c *dayCopy) keep(o op, days []time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failed != nil {
		return false
	}
	if c.days == nil {
		c.days = map[time.Time]bool{}
	}
	for _, d := range days {
		c.days[storemove.Day(d)] = true
	}
	c.behind += o.rows()
	if c.failed = c.kept.add(o.own()); c.failed != nil {
		c.kept.close()
		c.stop()
	}
	return true
}

// take returns what was kept since the last call.
func (c *dayCopy) take() (kept, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failed != nil {
		return kept{}, c.failed
	}
	k := c.kept
	c.kept = kept{dir: k.dir}
	return k, nil
}

// applied notes that rows more of what was kept are on the new engine. It returns errOutpaced
// when that engine no longer gets closer to what arrives.
func (c *dayCopy) applied(rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.behind -= rows
	switch now := time.Now(); {
	case c.leastAt.IsZero() || c.behind < c.least:
		c.least, c.leastAt = c.behind, now
	case now.Sub(c.leastAt) > outpacedAfter:
		return errOutpaced
	}
	return nil
}

// waited moves leastAt on by a wait for the old engine, which says nothing about how fast the
// new one is.
func (c *dayCopy) waited(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.leastAt.IsZero() {
		c.leastAt = c.leastAt.Add(d)
	}
}

// fail ends a copy that failed with err. It frees what is kept, and returns the days of the
// writes that were kept and why the copy failed first.
func (c *dayCopy) fail(err error) ([]time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failed == nil {
		c.failed = err
	}
	c.kept.close()
	return slices.Collect(maps.Keys(c.days)), c.failed
}

// toTarget makes a write, which goes to days, on the new engine, or keeps it while a day is
// being copied. opMu is held.
func (r *Router) toTarget(target *Side, o op, days []time.Time) {
	if c := r.copy.Load(); c != nil {
		if !c.keep(o, days) {
			r.taint(days...)
		}
		return
	}
	if err := r.applyTarget(target, o); err != nil {
		// What the new engine lacks, or only half has, is copied again before the switch.
		r.taint(days...)
		r.warn(err, o.rows())
	}
}

// applyTarget makes a write on the new engine within its time limit, and leaves the engine
// alone for a while when that fails.
func (r *Router) applyTarget(target *Side, o op) error {
	if time.Now().UnixNano() < r.down.Load() {
		return errTargetBackoff
	}
	ctx, cancel := context.WithTimeout(context.Background(), targetTimeout)
	defer cancel()
	if err := o.apply(ctx, target.Store); err != nil {
		r.down.Store(time.Now().Add(targetBackoff).UnixNano())
		return err
	}
	return nil
}

var errTargetBackoff = errors.New("flowdata: the new engine failed a moment ago and is left alone for now")

func (r *Router) warn(err error, rows int) {
	if errors.Is(err, errTargetBackoff) {
		return
	}
	r.warnMu.Lock()
	defer r.warnMu.Unlock()
	if time.Since(r.warned) < time.Minute {
		return
	}
	r.warned = time.Now()
	r.logger.Warn("writing Flow Data to the new engine failed; it is in the old one and the move copies the day again", "rows", rows, "err", err)
}

// copying reports whether a day is being copied.
func (r *Router) copying() bool { return r.copy.Load() != nil }

// Compact merges Rollup rows on the active engine and, while a move rests, on the new one. It
// can keep writes to DuckDB waiting for longer than a write to the new engine may take, so
// while a move goes on, copyDay does it at a time when none is made.
func (r *Router) Compact(ctx context.Context) error {
	active, target, _ := r.targets()
	err := active.Store.Compact(ctx)
	if target != nil && err == nil && r.quiet.Load() {
		if terr := target.Store.Compact(ctx); terr != nil && ctx.Err() == nil {
			r.warn(terr, 0)
		}
	}
	return err
}

// building says whether a builder may run: it may when nothing moves, and during a move
// only while the move is quiet (paused, or waiting for an engine that is down), when it runs
// on the old engine and the days it changed are copied again. While a move is copying, a
// build would change days already copied and the new engine can't repeat it.
func (r *Router) building() (run, moving bool) {
	moving = r.Moving()
	return !moving || r.quiet.Load(), moving
}

// BuildTopRemote builds Top Remote IPs on the active engine (see building).
func (r *Router) BuildTopRemote(ctx context.Context, now time.Time, watermark time.Duration) (int, error) {
	if err := r.buildingTop.Acquire(ctx, 1); err != nil {
		return 0, err
	}
	defer r.buildingTop.Release(1)
	run, moving := r.building()
	if !run {
		return 0, nil
	}
	n, err := r.read().BuildTopRemote(ctx, now, watermark)
	if moving && n > 0 {
		d := storemove.Day(now)
		r.taint(d, d.AddDate(0, 0, -1))
	}
	return n, err
}

// BuildDomainRollups builds Domain Rollups on the active engine (see building).
func (r *Router) BuildDomainRollups(ctx context.Context, now time.Time) (int, error) {
	if err := r.buildingDomain.Acquire(ctx, 1); err != nil {
		return 0, err
	}
	defer r.buildingDomain.Release(1)
	run, moving := r.building()
	if !run {
		return 0, nil
	}
	before, _ := r.read().DomainRollupsBuilt(ctx)
	n, err := r.read().BuildDomainRollups(ctx, now)
	if moving {
		after, _ := r.read().DomainRollupsBuilt(ctx)
		r.taintDomains(before, after)
	}
	return n, err
}

// taintDomains marks the days stale that Domain Rollups of Flows received in [before, after)
// can be on: from the day before, as far as a Flow can be ahead of its arrival. How far they
// are built is a Set.
func (r *Router) taintDomains(before, after time.Time) {
	days := []time.Time{SetsDay}
	if !before.IsZero() {
		for d := storemove.Day(before).AddDate(0, 0, -1); !d.After(after.Add(flow.FutureLimit)); d = d.AddDate(0, 0, 1) {
			days = append(days, d)
		}
	}
	r.taint(days...)
}

// DomainSettler is an engine that stores a chunk of Domain Rollups in more than one step.
type DomainSettler interface {
	// SettleDomainRollups finishes a chunk that a build left half stored, and says whether
	// there was one.
	SettleDomainRollups(ctx context.Context) (bool, error)
}

// settleDomains has the old engine finish a chunk of Domain Rollups that is half stored. The
// new engine would count that chunk whole on top of the half that was copied. No build runs
// while a day is copied, so once it is done there is none until the move rests.
func (r *Router) settleDomains(ctx context.Context, from *Side) error {
	ds, ok := from.Store.(DomainSettler)
	if !ok {
		return nil
	}
	before, err := from.Store.DomainRollupsBuilt(ctx)
	if err != nil {
		return err
	}
	settled, err := ds.SettleDomainRollups(ctx)
	if settled || err != nil {
		after, _ := from.Store.DomainRollupsBuilt(ctx)
		r.taintDomains(before, after)
	}
	if err != nil {
		return fmt.Errorf("finishing the last build of Domain Rollups: %w", err)
	}
	return nil
}

// RebuildDomainRollups counts an Exporter's Domain Rollups again, after a reprocess. It is
// refused during a move.
func (r *Router) RebuildDomainRollups(ctx context.Context, exporter netip.Addr, window time.Time) error {
	if err := r.replacing.Acquire(ctx, 1); err != nil {
		return err
	}
	defer r.replacing.Release(1)
	if r.Moving() {
		return ErrMoving
	}
	rb, ok := r.read().(ReprocessStore)
	if !ok {
		return errNoReprocess
	}
	return rb.RebuildDomainRollups(ctx, exporter, window)
}

// errNoReprocess is said for an engine that isn't a ReprocessStore, as Unavailable.
var errNoReprocess = errors.New("flowdata: the engine can't reprocess Flows")

// RewriteDay rewrites a day of the active engine. It is refused during a move.
func (r *Router) RewriteDay(ctx context.Context, t Table, day time.Time, rw Rewrite) error {
	if err := r.replacing.Acquire(ctx, 1); err != nil {
		return err
	}
	defer r.replacing.Release(1)
	if r.Moving() {
		return ErrMoving
	}
	rs, ok := r.read().(ReprocessStore)
	if !ok {
		return errNoReprocess
	}
	return rs.RewriteDay(ctx, t, day, rw)
}

// Follow passes on the Flows written to the active engine. A move that switches engines
// ends it, as it refuses the RewriteDay it is for.
func (r *Router) Follow(see func([]flow.Flow)) (stop func()) {
	rs, ok := r.read().(ReprocessStore)
	if !ok {
		return func() {}
	}
	return rs.Follow(see)
}

// FillDomains names stored Flows on the active engine and, during a move, on the new one,
// except while a day is copied: the new engine is busy replacing it, and the window is
// asked again once the copy is done.
func (r *Router) FillDomains(ctx context.Context, since time.Time, name func(local, remote netip.Addr, start time.Time) string) (int, error) {
	active, target, _ := r.targets()
	if target == nil {
		return active.Store.FillDomains(ctx, since, name)
	}
	n, err := active.Store.FillDomains(ctx, since, name)
	if err != nil {
		return n, err
	}
	if r.copying() {
		r.fillMu.Lock()
		if r.fillSince.IsZero() || since.Before(r.fillSince) {
			r.fillSince = since
		}
		r.fillName = name
		r.fillMu.Unlock()
		return n, nil
	}
	if time.Now().UnixNano() < r.down.Load() {
		r.taintSince(since)
		return n, nil
	}
	tctx, cancel := context.WithTimeout(context.Background(), 4*targetTimeout)
	defer cancel()
	if _, terr := target.Store.FillDomains(tctx, since, name); terr != nil {
		r.taintSince(since)
		r.warn(terr, 0)
	}
	return n, nil
}

// taintSince marks the days from since to now stale, for Flows the new engine wasn't named.
func (r *Router) taintSince(since time.Time) {
	var days []time.Time
	for d := storemove.Day(since); !d.After(time.Now()); d = d.AddDate(0, 0, 1) {
		days = append(days, d)
	}
	r.taint(days...)
}

// fillAgain names the Flows of the windows FillDomains skipped on the new engine during a copy.
func (r *Router) fillAgain(ctx context.Context, target *Side) {
	r.fillMu.Lock()
	since, name := r.fillSince, r.fillName
	r.fillSince, r.fillName = time.Time{}, nil
	r.fillMu.Unlock()
	if since.IsZero() || name == nil {
		return
	}
	if _, err := target.Store.FillDomains(ctx, since, name); err != nil && ctx.Err() == nil {
		r.warn(err, 0)
	}
}

// DropDay drops the day of t on the active engine and, during a move, on the new one too,
// so retention doesn't leave a day behind that the counts would then disagree on. While a
// day is copied the new engine is busy replacing it and the drop is left to the mover's
// count check, which finds the day on one side only and copies it again. It doesn't hold the
// Gate: a drop is long, and a hold on writes waiting behind it would stall ingest. One that
// lands on the old engine after the check leaves the new engine a day that retention drops
// at its next run.
func (r *Router) DropDay(ctx context.Context, t Table, day time.Time) (bool, error) {
	active, target, _ := r.targets()
	if target == nil {
		return active.Store.DropDay(ctx, t, day)
	}
	// During a move the builders may be behind, so a raw day Domain Rollups haven't counted
	// yet is kept until they have.
	if t == TableFlows {
		// The wait is bounded: builders that have been behind for longer than guardLimit
		// are not coming back soon, and a Flow Store at its cap can't wait for them.
		built, err := active.Store.DomainRollupsBuilt(ctx)
		if err == nil && !built.IsZero() && built.Before(storemove.Day(day).Add(24*time.Hour)) {
			if time.Since(built) <= guardLimit {
				return false, nil
			}
			r.logger.Warn("dropping a raw day that Domain Rollups haven't counted: the builders have been behind for too long", "day", day.Format("2006-01-02"), "counted_through", built)
		}
	}
	// An hour Table drops its month with the last day of it.
	first := storemove.Day(day).AddDate(0, 0, 1-day.UTC().Day())
	var month []time.Time
	for d := first; d.Month() == first.Month(); d = d.AddDate(0, 0, 1) {
		month = append(month, d)
	}
	r.touch(month...)
	defer r.touch(month...)
	dropped, err := active.Store.DropDay(ctx, t, day)
	if err != nil {
		return dropped, err
	}
	if r.copying() || time.Now().UnixNano() < r.down.Load() {
		return dropped, nil
	}
	tctx, cancel := context.WithTimeout(context.Background(), targetTimeout)
	defer cancel()
	if _, terr := target.Store.DropDay(tctx, t, day); terr != nil {
		r.warn(terr, 0)
	}
	return dropped, nil
}

// ImportDay adds rows to a day of the active engine. It is refused during a move.
func (r *Router) ImportDay(ctx context.Context, t Table, day time.Time, rows Rows) error {
	if err := r.replacing.Acquire(ctx, 1); err != nil {
		return err
	}
	defer r.replacing.Release(1)
	if r.Moving() {
		return ErrMoving
	}
	return r.read().ImportDay(ctx, t, day, rows)
}

// ReplaceDay replaces a day of the active engine. It is refused during a move.
func (r *Router) ReplaceDay(ctx context.Context, t Table, day time.Time, rows Rows) error {
	if err := r.replacing.Acquire(ctx, 1); err != nil {
		return err
	}
	defer r.replacing.Release(1)
	if r.Moving() {
		return ErrMoving
	}
	return r.read().ReplaceDay(ctx, t, day, rows)
}

func (r *Router) String() string { return fmt.Sprintf("flowdata router (moving: %v)", r.Moving()) }

// copyDay replaces day on to with day on from, for every Table, while writes go on without
// waiting. What doesn't fit in memory of the writes made meanwhile is kept in a file in dir.
//
// The cut: under opMu, between two writes, an export of the day's rows of every Table that
// has some is started on from, and from then on every write is kept for to instead of
// written to it, after it is written to from as usual. The cut waits until every export
// has begun, which is when its query has chosen the rows it reads (it has yielded its
// first batch or ended), so the exports are of one moment: they hold what the writes
// before the cut wrote, and none of what the writes after it write. ReplaceDay then makes
// each Table's day on to equal its export, and what was kept is written to to afterwards,
// whole writes in order, however many days each touches, so nothing is lost or doubled.
// A write is one unit however many Tables it touches, so a Flow in the copy always has its
// Rollups in it.
func (r *Router) copyDay(ctx context.Context, from, to *Side, day time.Time, dir string) (n int64, err error) {
	day = storemove.Day(day)
	if err := r.settleDomains(ctx, from); err != nil {
		return 0, err
	}
	if day.Equal(SetsDay) {
		return copySets(ctx, from.Store, to.Store)
	}
	if err := r.emptyTargetOnly(ctx, from, to, day); err != nil {
		return 0, err
	}

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &dayCopy{stop: cancel, kept: kept{dir: dir}}
	defer func() {
		// Writes kept for the new engine and dropped with a failed copy, or half applied by
		// it, are on the old engine only: every day they touch is copied again. When ctx has
		// ended the move is cancelled, which forgets those days, or Flowmon is stopping.
		if err != nil {
			var days []time.Time
			days, err = c.fail(err)
			r.taint(days...)
		}
	}()
	feeds, err := r.cut(cctx, from, day, c)
	if err != nil {
		return 0, err
	}
	defer r.copy.CompareAndSwap(c, nil)

	var exported atomic.Int64
	g, gctx := errgroup.WithContext(cctx)
	for _, f := range feeds {
		g.Go(func() error {
			err := to.Store.ReplaceDay(gctx, f.table, day, func(yield func([]Row) error) error {
				for b := range f.rows {
					exported.Add(int64(len(b)))
					if err := yield(b); err != nil {
						return err
					}
				}
				return f.err()
			})
			if err != nil {
				return fmt.Errorf("copying %s of %s: %w", f.table, day.Format("2006-01-02"), err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return 0, err
	}
	// Before the kept writes are made and while more are kept: on DuckDB this rewrites the hour
	// Rollups of a whole month, and writes would wait for it.
	if err := to.Store.Compact(cctx); err != nil {
		return 0, fmt.Errorf("compacting the copy: %w", err)
	}
	if err := r.replay(cctx, to, c); err != nil {
		return 0, err
	}
	// A copied list is as built, and as stale, as the one it was copied from. This reads the
	// old engine after the kept writes were applied to both, so a Flow that landed between
	// the cut and the list is stale on both.
	states, err := from.Store.TopRemoteState(ctx, day, day.Add(24*time.Hour))
	if err != nil {
		return 0, err
	}
	if err := to.Store.SetTopRemoteState(ctx, day, day.Add(24*time.Hour), states); err != nil {
		return 0, err
	}
	r.fillAgain(ctx, to)
	return exported.Load(), nil
}

// feed is the export of one Table's day, streaming while the new engine replaces it.
type feed struct {
	table Table
	rows  chan []Row
	// done is closed after errv is set.
	done chan struct{}
	errv error
}

func (f *feed) err() error {
	<-f.done
	return f.errv
}

// cut starts the exports of the day's Tables on from and, from the same moment, keeps
// writes for the new engine in c. It returns once every export has begun.
func (r *Router) cut(ctx context.Context, from *Side, day time.Time, c *dayCopy) ([]*feed, error) {
	var tables []Table
	for _, t := range Tables {
		days, err := from.Store.Days(ctx, t)
		if err != nil {
			return nil, fmt.Errorf("listing the days of %s: %w", t, err)
		}
		if slices.ContainsFunc(days, day.Equal) {
			tables = append(tables, t)
		}
	}
	if err := r.lockOps(ctx); err != nil {
		return nil, err
	}
	defer r.opMu.Release(1)
	held := time.NewTimer(storemove.HoldLimit)
	defer held.Stop()
	r.copy.Store(c)
	var feeds []*feed
	var begun []chan struct{}
	for _, t := range tables {
		f := &feed{table: t, rows: make(chan []Row, 2), done: make(chan struct{})}
		started := make(chan struct{})
		var once sync.Once
		begin := func() { once.Do(func() { close(started) }) }
		go func() {
			defer close(f.done)
			defer close(f.rows)
			f.errv = from.Store.ExportDay(ctx, t, day, func(b []Row) error {
				begin()
				select {
				case f.rows <- b:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			begin() // an export with no rows has begun when it ends
		}()
		feeds = append(feeds, f)
		begun = append(begun, started)
	}
	for i, started := range begun {
		select {
		case <-started:
		case <-ctx.Done():
			r.copy.CompareAndSwap(c, nil)
			return nil, ctx.Err()
		case <-held.C:
			r.copy.CompareAndSwap(c, nil)
			return nil, fmt.Errorf("the export of %s hadn't begun after %s, which is as long as writes may wait", feeds[i].table, storemove.HoldLimit)
		}
		select {
		case <-feeds[i].done:
			// Ended already: with an error it is the copy's.
			if err := feeds[i].errv; err != nil {
				r.copy.CompareAndSwap(c, nil)
				return nil, fmt.Errorf("exporting %s: %w", feeds[i].table, err)
			}
		default:
		}
	}
	return feeds, nil
}

// emptyTargetOnly empties the Tables of day that to holds and from does not: a drop that
// retention made on from alone while a copy was going on.
func (r *Router) emptyTargetOnly(ctx context.Context, from, to *Side, day time.Time) error {
	for _, t := range Tables {
		tdays, err := to.Store.Days(ctx, t)
		if err != nil {
			return fmt.Errorf("listing the days of %s: %w", t, err)
		}
		if !slices.ContainsFunc(tdays, day.Equal) {
			continue
		}
		fdays, err := from.Store.Days(ctx, t)
		if err != nil {
			return fmt.Errorf("listing the days of %s: %w", t, err)
		}
		if slices.ContainsFunc(fdays, day.Equal) {
			continue
		}
		// Whole-table days drop; a month of hour Rollups holds the day among others, so its
		// rows are replaced by none.
		if t == TableRollupHour || t == TableDomainHour || t == TableIfaceHour {
			err = to.Store.ReplaceDay(ctx, t, day, func(func([]Row) error) error { return nil })
		} else {
			_, err = to.Store.DropDay(ctx, t, day)
		}
		if err != nil {
			return fmt.Errorf("emptying %s of %s: %w", t, day.Format("2006-01-02"), err)
		}
	}
	return nil
}

// replay writes what was kept during the copy to the new engine, in rounds that don't hold
// writes, until a short tail is left; that is written under opMu so nothing can slip in
// after it. Each round empties the buffer, so what waits is only what arrived during it,
// which is less each time as long as the new engine is faster than what arrives. When it
// isn't, applied says so.
func (r *Router) replay(ctx context.Context, to *Side, c *dayCopy) error {
	for {
		// A write to an old engine that is away holds opMu until it is back.
		began := time.Now()
		if err := r.lockOps(ctx); err != nil {
			return err
		}
		c.waited(time.Since(began))
		k, err := c.take()
		if err != nil {
			r.opMu.Release(1)
			return err
		}
		if k.rows <= tailRows {
			r.copy.Store(nil)
			err := applyAll(ctx, to, c, &k)
			r.opMu.Release(1)
			return err
		}
		r.opMu.Release(1)
		if err := applyAll(ctx, to, c, &k); err != nil {
			return err
		}
	}
}

// applyAll makes the writes in k, which c kept, on the new engine.
func applyAll(ctx context.Context, to *Side, c *dayCopy, k *kept) error {
	return k.each(func(o op) error {
		// A write that fails leaves a gap, so the failure fails the copy.
		wctx, cancel := context.WithTimeout(ctx, 4*targetTimeout)
		defer cancel()
		if err := o.apply(wctx, to.Store); err != nil {
			return fmt.Errorf("writing what arrived while the day was copied: %w", err)
		}
		return c.applied(o.rows())
	})
}
