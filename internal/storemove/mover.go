// Package storemove moves a store between storage engines without a gap (ADR 0010,
// ticket #225). It knows a store only by its day operations, so the Log Store uses it
// first and Flow Data joins later (#235) with no change here.
//
// A move goes in steps:
//
//  1. New data is written to both engines (the Subject's dual write, under a Gate).
//  2. Each day is copied from the old engine to the new one and its count is checked.
//  3. With every day equal, and writes held for a moment, reads switch in one step and
//     writing to the old engine stops.
//  4. The old copy stays until a person asks to delete it.
//
// Progress is kept in a Ledger, so a move resumes after a restart. A day that was half
// copied is not a problem: ImportDay replaces a day all at once or not at all, so copying
// it again leaves one complete copy.
package storemove

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Builtin is the engine ID of the embedded DuckDB, which needs no connection. Any other
// ID is a saved or environment connection (storeengine.Connections).
const Builtin = "duckdb"

// Side is one engine's copy of a store, as the mover sees it: the day operations.
type Side interface {
	// Days lists the UTC days that hold data, oldest first.
	Days(ctx context.Context) ([]time.Time, error)
	// CountDay is how many records the day holds.
	CountDay(ctx context.Context, day time.Time) (int64, error)
	// DropDay removes the day and frees its space for reuse.
	DropDay(ctx context.Context, day time.Time) error
	Close() error
}

// Counter is a Side that can count many days at once, which is cheaper than asking day by
// day when a day is the sum of many tables (Flow Data). The mover uses it when it has it.
type Counter interface {
	CountDays(ctx context.Context, days []time.Time) (map[time.Time]int64, error)
}

// countDays counts every day of the list on a side.
func countDays(ctx context.Context, s Side, days []time.Time) (map[time.Time]int64, error) {
	if c, ok := s.(Counter); ok {
		return c.CountDays(ctx, days)
	}
	out := make(map[time.Time]int64, len(days))
	for _, d := range days {
		n, err := s.CountDay(ctx, d)
		if err != nil {
			return nil, err
		}
		out[d] = n
	}
	return out, nil
}

// Comparer is a Side that can compare itself with another more closely than by counts,
// per table and day, and says which of the days differ. The mover asks it, under the hold on
// writes, in place of comparing counts.
type Comparer interface {
	Differ(ctx context.Context, other Side, days []time.Time) ([]time.Time, error)
}

// Staler is a Subject that knows days the new engine may lack data on, such as a write that
// failed on it: TakeStale returns them and forgets them, and the mover copies them again.
type Staler interface{ TakeStale() []time.Time }

// Quieter is a Subject told when a move isn't copying (paused, or waiting after a failure),
// so a store may do on the old engine what it holds back while a move copies. Quiet(false)
// returns once that has ended, and fails only when ctx ends first.
type Quieter interface {
	Quiet(ctx context.Context, quiet bool) error
}

// Readier is a Subject that can say its old engine can't be moved from right now.
type Readier interface{ Ready() error }

// Subject adapts one kind of store, such as the Log Store, to the mover.
type Subject interface {
	// Open connects to the engine with id (Builtin or a connection's ID).
	Open(ctx context.Context, id string) (Side, error)
	// Active is the engine that serves reads and writes now.
	Active() Side
	// CopyDay replaces day on to with day on from, all at once or not at all, and returns
	// how many records the day holds on to afterwards. It uses ExportDay and ImportDay.
	// Writes to the active engine never wait for it: what is written to the day meanwhile
	// is kept and written to to once the copy is in, so none is lost or doubled.
	CopyDay(ctx context.Context, from, to Side, day time.Time) (int64, error)
	// BeginDual starts writing new data to to as well as to the active engine, taking gate
	// around every write. It returns once the writes that were under way, which go to the
	// active engine alone, have ended, and fails only when ctx ends first. It is called again
	// after a restart.
	BeginDual(ctx context.Context, to Side, gate *Gate) error
	// CancelDual stops writing to the engine passed to BeginDual, which stays as it is.
	CancelDual()
	// Promote makes the engine passed to BeginDual the one that serves reads, stops
	// writing to the old one and returns it.
	Promote() (old Side)
}

// State is a move's progress, kept in the Ledger.
type State struct {
	// Store is the Subject's name, such as "logs".
	Store string
	// Active is the engine that serves reads; Builtin when nothing was ever moved.
	Active string
	// Target is the engine being moved to; empty when no move is going on.
	Target string
	Paused bool
	// Old is the engine that holds the old copy after a switch, until it is deleted.
	Old string
	// Started is when the move began; Switched when reads switched.
	Started, Switched time.Time
	// Copied are the days already copied and checked, with how many records each held.
	Copied map[time.Time]int64
}

// Ledger keeps State in local state, so a move resumes after a restart. *flowstore.Store
// implements it.
type Ledger interface {
	// Move returns the state of store; the zero State (Active Builtin) if it never moved.
	Move(ctx context.Context, store string) (State, error)
	// SaveMove replaces the state of the store, with its Copied days, all at once.
	SaveMove(ctx context.Context, s State) error
	// SaveCopied records one day as copied.
	SaveCopied(ctx context.Context, store string, day time.Time, records int64) error
}

// HoldLimit is how long the mover may hold a store's writes at a time, for the final check
// and for the moment a day is cut. What arrives meanwhile waits in a queue of 100,000 Flows
// or Log Lines, so this is safe up to about 1,600 a second. A variable so tests can shorten it.
var HoldLimit = time.Minute

// errHeld says the final check didn't fit in HoldLimit.
var errHeld = errors.New("the final check took too long to keep writes waiting; it is tried again")

// Toucher is a Subject that knows which days are written to. The Mover then compares every
// day before it holds writes, and in the final check only those touched since.
type Toucher interface {
	// TakeTouched lists the days a write, or a drop, that has ended may have changed on
	// either engine since the last call, and forgets them.
	TakeTouched() []time.Time
}

// errDiffer says days differed between the engines at the final check and are copied again.
var errDiffer = errors.New("days differ between the engines")

// Errors the HTTP layer turns into answers.
var (
	ErrBusy         = errors.New("this store is already moving")
	ErrSameEngine   = errors.New("this store already uses that engine")
	ErrOldCopy      = errors.New("delete the old copy first: it is on another engine than the one you picked")
	ErrOpen         = errors.New("the new engine can't be opened")
	ErrNotMoving    = errors.New("this store isn't moving")
	ErrNoOldCopy    = errors.New("there is no old copy to delete")
	ErrNotPaused    = errors.New("this move isn't paused")
	ErrAlreadyPause = errors.New("this move is already paused")
	// ErrSourceDown means the engine the store is on can't be read, so nothing can be copied.
	ErrSourceDown = errors.New("the store's own engine can't be reached, so it can't be moved")
)

// Phase says where a store is.
type Phase string

// Phases of a store.
const (
	Idle     Phase = "idle"
	Moving   Phase = "moving"
	Paused   Phase = "paused"
	Switched Phase = "switched" // moved; the old copy awaits deletion
)

// Status is what the settings card and the footer show.
type Status struct {
	Store, Label string
	Phase        Phase
	// Active serves reads. Target is where it is moving to. Old holds the old copy.
	Active, Target, Old string
	// Opening is the engine Start is connecting to, before the move begins.
	Opening           string
	Started, Switched time.Time
	DaysTotal         int
	DaysCopied        int
	RecordsTotal      int64
	RecordsCopied     int64
	// ETA is how long the rest of the copy is expected to take; nil until a day has been
	// copied in this run of Flowmon.
	ETA *time.Duration
	// Waiting says why the move isn't going on right now: the new engine is unreachable,
	// a copy failed, or the counts of a day differ and it is copied again.
	Waiting string
}

// Options configure a Mover.
type Options struct {
	Subject Subject
	Ledger  Ledger
	// Label is the store's name in the UI, such as "Log Store".
	Label string
	// Describe names an engine ID in words for the audit log, such as "ClickHouse (prod)".
	Describe func(id string) string
	// Audit records what the mover does by itself, which is the switch. What a person
	// presses is audited where the request is made.
	Audit func(summary string)
	// Exists says whether the engine with id can still be connected to; Start asks after
	// it opened the engine, so a connection removed meanwhile fails the start.
	Exists func(ctx context.Context, id string) bool
	Logger *slog.Logger
	// Retry is how long to wait after a failure before trying again. 0 means 15 seconds.
	Retry time.Duration
	Now   func() time.Time
	// CloseDelay is how long the old engine stays open after the switch, for reads that
	// were under way. 0 means 10 seconds.
	CloseDelay time.Duration
}

// Mover runs the moves of one store.
type Mover struct {
	o    Options
	name string

	mu       sync.Mutex
	st       State
	running  bool // a move goroutine is going
	deleting bool
	// opening is the engine Start is connecting to, so nobody removes its connection meanwhile.
	opening string
	// uses is a copy of the engines in use that Uses reads without m.mu. Connections asks
	// it while it lists connections, which the mover itself does under m.mu.
	uses   atomic.Pointer[[3]string]
	cancel context.CancelFunc
	done   chan struct{} // closed when the move goroutine has ended
	wake   chan struct{}
	gate   *Gate

	// progress, guarded by mu
	daysTotal     int
	recordsTotal  int64
	recordsCopied int64
	copiedRun     int64         // records copied since Flowmon started, for the ETA
	copyTime      time.Duration // time spent copying them
	remaining     int64         // records in days not yet copied
	waiting       string
	planDays      map[time.Time]bool // the days of the current plan
	// closers are the delayed closes of an old engine, which Close runs at once.
	closers map[*time.Timer]Side
}

// New returns a Mover for the store named by subject. Call Resume once to pick up a move
// that was going on when Flowmon stopped.
func New(name string, o Options) *Mover {
	if o.Retry <= 0 {
		o.Retry = 15 * time.Second
	}
	if o.CloseDelay <= 0 {
		o.CloseDelay = 10 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Describe == nil {
		o.Describe = func(id string) string { return id }
	}
	return &Mover{o: o, name: name, wake: make(chan struct{}, 1), st: State{Store: name, Active: Builtin, Copied: map[time.Time]int64{}},
		closers: map[*time.Timer]Side{}}
}

// Name is the store's name in state, such as "logs".
func (m *Mover) Name() string { return m.name }

// Describe names an engine ID in words.
func (m *Mover) Describe(id string) string { return m.o.Describe(id) }

// Uses reports whether the engine with id is in use by the store: it serves it, a move is
// going to it or opening it, or it holds the old copy. It never takes the Mover's lock, so
// code that runs while the Mover holds it can ask.
func (m *Mover) Uses(id string) bool {
	u := m.uses.Load()
	return u != nil && id != "" && (u[0] == id || u[1] == id || u[2] == id)
}

// publish updates what Uses reads. m.mu is held.
func (m *Mover) publish() {
	target := m.st.Target
	if target == "" {
		target = m.opening
	}
	m.uses.Store(&[3]string{m.st.Active, target, m.st.Old})
}

// ActiveID reads which engine serves the store from the Ledger. main opens that engine
// before it builds the Mover.
func ActiveID(ctx context.Context, l Ledger, store string) (string, error) {
	s, err := l.Move(ctx, store)
	if err != nil {
		return "", err
	}
	return s.Active, nil
}

// Resume loads the state and, if a move was going on, carries on with it in the
// background until Close or ctx ends. The new engine may be down at start: the move
// waits and writes go on to the old one.
func (m *Mover) Resume(ctx context.Context) error {
	st, err := m.o.Ledger.Move(ctx, m.name)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.st = st
	m.publish()
	if m.st.Copied == nil {
		m.st.Copied = map[time.Time]int64{}
	}
	if st.Target != "" {
		m.launch(nil)
	}
	return nil
}

// Close stops a move that is going on and waits for it to let go of the new engine. Its
// progress is kept.
func (m *Mover) Close() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for t, side := range m.closers {
		if t.Stop() {
			_ = side.Close()
		}
		delete(m.closers, t)
	}
}

// Start begins moving the store to the engine with id. The new engine is opened first, so
// an engine that can't be reached is an error now.
func (m *Mover) Start(ctx context.Context, target string) error {
	m.mu.Lock()
	switch {
	case m.running || m.st.Target != "" || m.deleting:
		m.mu.Unlock()
		return ErrBusy
	case target == m.st.Active:
		m.mu.Unlock()
		return ErrSameEngine
	case m.st.Old != "" && m.st.Old != target:
		m.mu.Unlock()
		return ErrOldCopy
	}
	if r, ok := m.o.Subject.(Readier); ok {
		if err := r.Ready(); err != nil {
			m.mu.Unlock()
			return fmt.Errorf("%w: %v", ErrSourceDown, err)
		}
	}
	m.deleting, m.opening = true, target // holds the others off while the engine opens
	m.publish()
	m.mu.Unlock()
	side, err := m.o.Subject.Open(ctx, target)
	if err == nil && m.o.Exists != nil && !m.o.Exists(ctx, target) {
		// Removed while it was opening: the removal didn't see the move yet.
		_ = side.Close()
		err = errors.New("the connection was removed")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleting = false
	if err != nil {
		m.opening = ""
		m.publish()
		return fmt.Errorf("%w: %v", ErrOpen, err)
	}
	next := m.st
	next.Target, next.Paused, next.Old = target, false, ""
	next.Started, next.Switched = m.o.Now().UTC(), time.Time{}
	next.Copied = map[time.Time]int64{}
	if err := m.o.Ledger.SaveMove(ctx, next); err != nil {
		side.Close()
		m.opening = ""
		m.publish()
		return err
	}
	// The target is in m.st before opening is let go, in one publish, so the engine is
	// never seen as unused in between.
	m.st, m.opening = next, ""
	m.publish()
	m.resetProgress()
	m.launch(side)
	return nil
}

func (m *Mover) resetProgress() {
	m.daysTotal, m.recordsTotal, m.recordsCopied, m.remaining, m.waiting = 0, 0, 0, 0, ""
	m.copiedRun, m.copyTime = 0, 0
	m.planDays = nil
}

// launch starts the goroutine that carries the move out. m.mu is held. side is the new
// engine if it is already open.
func (m *Mover) launch(side Side) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.cancel, m.done, m.running = cancel, done, true
	m.gate = NewGate()
	go func() {
		defer close(done)
		m.run(ctx, side)
		cancel()
		m.mu.Lock()
		m.running = false
		m.mu.Unlock()
	}()
}

// Pause stops copying. Writes still go to both engines, so nothing is missed. It is kept
// across a restart.
func (m *Mover) Pause(ctx context.Context) error { return m.setPaused(ctx, true) }

// Continue resumes a paused move.
func (m *Mover) Continue(ctx context.Context) error { return m.setPaused(ctx, false) }

func (m *Mover) setPaused(ctx context.Context, paused bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.st.Target == "":
		return ErrNotMoving
	case paused && m.st.Paused:
		return ErrAlreadyPause
	case !paused && !m.st.Paused:
		return ErrNotPaused
	}
	next := m.st
	next.Paused = paused
	if err := m.o.Ledger.SaveMove(ctx, next); err != nil {
		return err
	}
	m.st = next
	m.publish()
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return nil
}

// Cancel abandons a move: it stops copying, stops writing to the new engine and closes it,
// and forgets the progress. The store goes on as before, on the engine it was on. What
// was copied stays on the new engine until a move to it copies over it or someone deletes
// it there. It works while the new engine is down.
func (m *Mover) Cancel(ctx context.Context) error {
	m.mu.Lock()
	if m.st.Target == "" {
		m.mu.Unlock()
		return ErrNotMoving
	}
	cancel, done := m.cancel, m.done
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.Target == "" {
		return ErrNotMoving // it switched while this waited
	}
	m.o.Subject.CancelDual()
	next := m.st
	next.Target, next.Paused, next.Started, next.Copied = "", false, time.Time{}, map[time.Time]int64{}
	if err := m.o.Ledger.SaveMove(ctx, next); err != nil {
		return err
	}
	m.st = next
	m.publish()
	m.resetProgress()
	return nil
}

// DeleteOld deletes the old copy after a switch: every day on the old engine. A dropped
// day frees its space (DuckDB checkpoints, ClickHouse drops the partition). It returns how
// many days it dropped. Nothing else deletes it.
func (m *Mover) DeleteOld(ctx context.Context) (int, error) {
	m.mu.Lock()
	if m.st.Old == "" {
		m.mu.Unlock()
		return 0, ErrNoOldCopy
	}
	if m.running || m.deleting {
		m.mu.Unlock()
		return 0, ErrBusy
	}
	m.deleting = true
	old := m.st.Old
	m.mu.Unlock()
	n, err := m.deleteOld(ctx, old)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleting = false
	if err != nil {
		return n, err
	}
	next := m.st
	next.Old = ""
	if err := m.o.Ledger.SaveMove(ctx, next); err != nil {
		return n, err
	}
	m.st = next
	m.publish()
	return n, nil
}

func (m *Mover) deleteOld(ctx context.Context, old string) (int, error) {
	side, err := m.o.Subject.Open(ctx, old)
	if err != nil {
		return 0, fmt.Errorf("opening the old copy: %w", err)
	}
	days, err := side.Days(ctx)
	if err == nil {
		for _, d := range days {
			if err = side.DropDay(ctx, d); err != nil {
				break
			}
		}
	}
	if cerr := side.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, fmt.Errorf("deleting the old copy: %w", err)
	}
	return len(days), nil
}

// Status says where the store is and how far a move has got.
func (m *Mover) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{Store: m.name, Label: m.o.Label, Phase: Idle, Active: m.st.Active, Target: m.st.Target, Old: m.st.Old,
		Started: m.st.Started, Switched: m.st.Switched}
	s.Opening = m.opening
	switch {
	case m.st.Target != "" && m.st.Paused:
		s.Phase = Paused
	case m.st.Target != "":
		s.Phase = Moving
	case m.st.Old != "":
		s.Phase = Switched
	}
	if m.st.Target == "" {
		return s
	}
	copied := 0
	for d := range m.st.Copied {
		if m.planDays[d] {
			copied++
		}
	}
	s.DaysTotal, s.DaysCopied = m.daysTotal, copied
	s.RecordsTotal, s.RecordsCopied = m.recordsTotal, m.recordsCopied
	s.Waiting = m.waiting
	if m.copiedRun > 0 && m.copyTime > 0 {
		eta := time.Duration(float64(m.remaining) / (float64(m.copiedRun) / float64(m.copyTime)))
		s.ETA = &eta
	}
	return s
}

func (m *Mover) setWaiting(msg string) {
	m.mu.Lock()
	m.waiting = msg
	m.mu.Unlock()
}

// sleep waits d, or until ctx ends; it reports whether ctx is still live.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// run is the move: connect, then copy and check until the switch.
func (m *Mover) run(ctx context.Context, to Side) {
	m.mu.Lock()
	target := m.st.Target
	m.mu.Unlock()
	for to == nil {
		side, err := m.o.Subject.Open(ctx, target)
		if err == nil {
			to = side
			break
		}
		m.o.Logger.Warn("the move waits: the new engine can't be opened; writes go on to the old one", "store", m.name, "err", err)
		m.setWaiting("The new engine can't be reached: " + err.Error())
		if !sleep(ctx, m.o.Retry) {
			return
		}
	}
	if m.o.Subject.BeginDual(ctx, to, m.gate) != nil {
		_ = to.Close() // ctx ended
		return
	}
	differs := 0
	for ctx.Err() == nil {
		if !m.waitWhilePaused(ctx) {
			break
		}
		switched, err := m.pass(ctx, to)
		if switched {
			return
		}
		if err != nil && ctx.Err() == nil {
			m.o.Logger.Warn("the move waits", "store", m.name, "err", err)
			m.setWaiting(err.Error())
			// A failure leaves the move idle for a while; days that differ are copied at once.
			if errors.Is(err, errDiffer) {
				differs++
			} else {
				differs = 0
			}
			// Days that differ are copied at once, but not back to back for ever: after a few
			// rounds the move rests as it does after a failure, which lets builders run.
			failed := !errors.Is(err, errDiffer) || differs >= 3
			if failed {
				m.quiet(ctx, true)
			}
			sleep(ctx, m.o.Retry)
			if failed {
				m.quiet(ctx, false)
			}
		}
	}
	// Flowmon is stopping: the move resumes at the next start.
	_ = to.Close()
}

// quiet tells the Subject whether the move is copying. After quiet(ctx, false) the caller
// asks ctx whether to go on.
func (m *Mover) quiet(ctx context.Context, q bool) {
	if qr, ok := m.o.Subject.(Quieter); ok {
		_ = qr.Quiet(ctx, q) // fails only with ctx
	}
}

// waitWhilePaused returns when the move isn't paused, or ctx ends. It reports whether ctx is
// still live.
func (m *Mover) waitWhilePaused(ctx context.Context) bool {
	waited := false
	for {
		m.mu.Lock()
		paused := m.st.Paused
		m.mu.Unlock()
		if !paused {
			if waited {
				m.quiet(ctx, false)
			}
			return ctx.Err() == nil
		}
		if !waited {
			waited = true
			m.quiet(ctx, true)
		}
		select {
		case <-ctx.Done():
			return false
		case <-m.wake:
		}
	}
}

func (m *Mover) isPaused() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.Paused
}

// pass copies every day not yet copied, then checks every day under a hold on writes and
// switches if they all match. It reports whether it switched.
func (m *Mover) pass(ctx context.Context, to Side) (bool, error) {
	from := m.o.Subject.Active()
	days, counts, err := m.plan(ctx, from, to)
	if err != nil {
		return false, err
	}
	for _, day := range days {
		if m.isPaused() {
			return false, nil
		}
		if err := m.copyDay(ctx, from, to, day, counts[day]); err != nil {
			return false, fmt.Errorf("copying %s: %w", day.Format("2006-01-02"), err)
		}
	}
	if m.isPaused() {
		return false, nil
	}
	settled, err := m.settle(ctx, from, to)
	if err != nil {
		return false, err
	}
	if m.isPaused() {
		return false, nil
	}
	return m.switchIfEqual(ctx, from, to, settled)
}

// settle compares every day while writes go on, which takes as long as the store is big, and
// returns the days that are equal. A day that differs without having been written to is
// marked not copied. It returns nil when the Subject can't tell which days are written to.
func (m *Mover) settle(ctx context.Context, from, to Side) (map[time.Time]bool, error) {
	cmp, ok := from.(Comparer)
	touch, ok2 := m.o.Subject.(Toucher)
	if !ok || !ok2 {
		return nil, nil
	}
	touch.TakeTouched()
	every, err := bothDays(ctx, from, to)
	if err != nil {
		return nil, err
	}
	differ, err := cmp.Differ(ctx, to, every)
	if err != nil {
		return nil, err
	}
	settled := map[time.Time]bool{}
	for _, d := range every {
		settled[d] = true
	}
	touched := touch.TakeTouched()
	for _, d := range touched {
		delete(settled, Day(d))
	}
	var wrong []time.Time
	for _, d := range differ {
		// One that is being written to can differ for a moment. The final check decides.
		if settled[Day(d)] {
			wrong = append(wrong, Day(d))
		}
		delete(settled, Day(d))
	}
	if len(wrong) > 0 {
		if err := m.unmark(ctx, wrong); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %d days will be copied again", errDiffer, len(wrong))
	}
	return settled, nil
}

// bothDays lists the days either engine has.
func bothDays(ctx context.Context, from, to Side) ([]time.Time, error) {
	fd, err := from.Days(ctx)
	if err != nil {
		return nil, err
	}
	td, err := to.Days(ctx)
	if err != nil {
		return nil, err
	}
	days := map[time.Time]bool{}
	for _, d := range append(fd, td...) {
		days[Day(d)] = true
	}
	return slices.Collect(maps.Keys(days)), nil
}

// plan lists the days to copy: every day either engine holds that isn't copied yet, the
// old engine's oldest first. A day only the new engine holds is copied too, which empties it.
func (m *Mover) plan(ctx context.Context, from, to Side) ([]time.Time, map[time.Time]int64, error) {
	fd, err := from.Days(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the days of the old engine: %w", err)
	}
	td, err := to.Days(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the days of the new engine: %w", err)
	}
	all := map[time.Time]bool{}
	for _, d := range append(fd, td...) {
		all[Day(d)] = true
	}
	if err := m.markStale(ctx); err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	copied := m.st.Copied
	m.mu.Unlock()
	var todo []time.Time
	var total, remaining int64
	every := make([]time.Time, 0, len(all))
	for d := range all {
		every = append(every, d)
	}
	counts, err := countDays(ctx, from, every)
	if err != nil {
		return nil, nil, fmt.Errorf("counting the days of the old engine: %w", err)
	}
	for d, n := range counts {
		total += n
		if _, done := copied[d]; !done {
			todo = append(todo, d)
			remaining += n
		}
	}
	slices.SortFunc(todo, func(a, b time.Time) int { return a.Compare(b) })
	m.mu.Lock()
	m.daysTotal, m.recordsTotal, m.remaining, m.planDays = len(all), total, remaining, all
	m.recordsCopied = total - remaining
	m.waiting = ""
	m.mu.Unlock()
	return todo, counts, nil
}

// markStale takes the days the Subject says the new engine may lack data on out of the days
// copied, so they are copied again.
func (m *Mover) markStale(ctx context.Context) error {
	st, ok := m.o.Subject.(Staler)
	if !ok {
		return nil
	}
	return m.unmark(ctx, st.TakeStale())
}

func (m *Mover) unmark(ctx context.Context, days []time.Time) error {
	if len(days) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.st
	next.Copied = map[time.Time]int64{}
	for d, n := range m.st.Copied {
		if !slices.ContainsFunc(days, func(x time.Time) bool { return Day(x).Equal(d) }) {
			next.Copied[d] = n
		}
	}
	if len(next.Copied) == len(m.st.Copied) {
		return nil
	}
	if err := m.o.Ledger.SaveMove(ctx, next); err != nil {
		return err
	}
	m.st = next
	return nil
}

// copyDay copies one day and checks the counts. Writes go on meanwhile (see Subject.CopyDay).
func (m *Mover) copyDay(ctx context.Context, from, to Side, day time.Time, expected int64) error {
	began := time.Now()
	n, err := m.o.Subject.CopyDay(ctx, from, to, day)
	if err != nil {
		return err
	}
	if err := m.o.Ledger.SaveCopied(ctx, m.name, day, n); err != nil {
		return err
	}
	m.mu.Lock()
	m.st.Copied[day] = n
	m.remaining -= expected
	m.recordsCopied += n
	m.copiedRun += n
	m.copyTime += time.Since(began)
	m.mu.Unlock()
	return nil
}

// switchIfEqual holds all writes, for HoldLimit at most, compares every day that isn't
// settled on both engines, and when they all match makes the new engine the one that serves reads, in one step. A day that
// differs, because a write to the new engine failed or a day was dropped on one side
// only, is marked not copied, so the next pass copies it again.
func (m *Mover) switchIfEqual(ctx context.Context, from, to Side, settled map[time.Time]bool) (bool, error) {
	switched, active, old, err := m.trySwitch(ctx, from, to, settled)
	// Said after the locks are let go: naming an engine reads the connections, which ask
	// the Mover which engines are in use.
	if switched && m.o.Audit != nil {
		m.o.Audit(fmt.Sprintf("%s now reads from %s. The old copy on %s stays until it is deleted.",
			m.o.Label, m.o.Describe(active), m.o.Describe(old)))
	}
	return switched, err
}

// finalCheck lists the days that differ, of those that aren't settled or were touched since.
func (m *Mover) finalCheck(ctx context.Context, from, to Side, settled map[time.Time]bool) ([]time.Time, error) {
	every, err := bothDays(ctx, from, to)
	if err != nil {
		return nil, err
	}
	if touch, ok := m.o.Subject.(Toucher); ok && settled != nil {
		for _, d := range touch.TakeTouched() {
			delete(settled, Day(d))
		}
	}
	every = slices.DeleteFunc(every, func(d time.Time) bool { return settled[d] })
	if cmp, ok := from.(Comparer); ok {
		return cmp.Differ(ctx, to, every)
	}
	a, err := countDays(ctx, from, every)
	if err != nil {
		return nil, err
	}
	b, err := countDays(ctx, to, every)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(every, func(d time.Time) bool { return a[d] == b[d] }), nil
}

// trySwitch is the check and the switch, under a hold on every write. It calls nothing
// that could come back to the Mover.
func (m *Mover) trySwitch(ctx context.Context, from, to Side, settled map[time.Time]bool) (switched bool, active, old string, err error) {
	held, cancel := context.WithTimeoutCause(ctx, HoldLimit, errHeld)
	defer cancel()
	release, err := m.gate.HoldAll(held)
	if err != nil {
		return false, "", "", context.Cause(held)
	}
	defer release()
	differ, err := m.finalCheck(held, from, to, settled)
	if err != nil {
		if errors.Is(context.Cause(held), errHeld) {
			err = errHeld
		}
		return false, "", "", err
	}
	// Days a write or a build may have left behind on the new engine, which no comparison
	// could see if it was lost with a restart's memory, are copied again too.
	if st, ok := m.o.Subject.(Staler); ok {
		for _, d := range st.TakeStale() {
			if !slices.ContainsFunc(differ, func(x time.Time) bool { return x.Equal(Day(d)) }) {
				differ = append(differ, Day(d))
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(differ) > 0 {
		next := m.st
		next.Copied = map[time.Time]int64{}
		for d, n := range m.st.Copied {
			if !slices.Contains(differ, d) {
				next.Copied[d] = n
			}
		}
		if err := m.o.Ledger.SaveMove(ctx, next); err != nil {
			return false, "", "", err
		}
		m.st = next
		m.publish()
		return false, "", "", fmt.Errorf("%w: %d days will be copied again", errDiffer, len(differ))
	}
	next := m.st
	next.Old, next.Active, next.Target = m.st.Active, m.st.Target, ""
	next.Paused, next.Switched, next.Copied = false, m.o.Now().UTC(), map[time.Time]int64{}
	if err := m.o.Ledger.SaveMove(ctx, next); err != nil {
		return false, "", "", err
	}
	m.st = next
	m.publish()
	oldSide := m.o.Subject.Promote()
	var closer *time.Timer
	closer = time.AfterFunc(m.o.CloseDelay, func() {
		m.mu.Lock()
		_, pending := m.closers[closer]
		delete(m.closers, closer)
		m.mu.Unlock()
		if pending {
			_ = oldSide.Close()
		}
	})
	m.closers[closer] = oldSide
	return true, next.Active, next.Old, nil
}
