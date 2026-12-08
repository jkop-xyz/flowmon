// Package ownlog is Flowmon's own log (#219): a slog handler that masks secrets and sends
// each record to stdout, to an in-memory ring buffer, and to the Log Store; the level
// switch the System logs page turns; and the History the page reads.
package ownlog

import (
	"log/slog"
	"sync"
	"time"
)

// Clock is the time source LevelSwitch uses, so a test can move time instead of sleeping.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f once after d, unless the returned stop func is called first.
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }
func (systemClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}

// Actor is who changed the level. The zero Actor is Flowmon itself, for the timed revert.
type Actor struct {
	UserID, Username   string
	TokenID, TokenName string
	ClientIP           string
}

// Change is one level change, for the audit log.
type Change struct {
	At       time.Time
	Actor    Actor
	From, To slog.Level
	// For is how long the change was asked to last; 0 means until restart.
	For time.Duration
	// Until is when the level goes back by itself; zero for "until restart", for a revert,
	// and when the level set is the starting one so there is nothing to go back from.
	Until time.Time
	// Reverted marks the automatic return to the starting level.
	Reverted bool
}

// LevelSwitch owns the slog.LevelVar, the timer that puts it back, and the audit write
// of every change. The level starts at the configured one (FLOWMON_LOG_LEVEL), which is
// also what a timed change returns to.
type LevelSwitch struct {
	// Var is the level slog handlers read.
	Var   *slog.LevelVar
	base  slog.Level
	clock Clock
	audit func(Change)

	mu   sync.Mutex
	end  time.Time // zero when no revert is pending
	stop func() bool
	seq  int
}

// NewLevelSwitch starts at base. audit is called, outside the switch's lock, for every
// change including the revert. clock nil is the system clock.
func NewLevelSwitch(base slog.Level, clock Clock, audit func(Change)) *LevelSwitch {
	if clock == nil {
		clock = systemClock{}
	}
	s := &LevelSwitch{Var: new(slog.LevelVar), base: base, clock: clock, audit: audit}
	s.Var.Set(base)
	return s
}

// SetAudit sets what records a change; it can be called once the audit log exists.
func (s *LevelSwitch) SetAudit(audit func(Change)) {
	s.mu.Lock()
	s.audit = audit
	s.mu.Unlock()
}

func (s *LevelSwitch) auditFunc() func(Change) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.audit
}

// State is the level in effect and when it goes back.
type State struct {
	Level slog.Level
	// Base is the level Flowmon started with and goes back to.
	Base slog.Level
	// RevertAt is when the level goes back; zero when it stays until restart or is already the base.
	RevertAt time.Time
}

// State reports the current level.
func (s *LevelSwitch) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return State{Level: s.Var.Level(), Base: s.base, RevertAt: s.end}
}

// Set changes the level. A positive d returns it to the starting level after d; 0 keeps
// it until restart. A new Set replaces any pending revert.
func (s *LevelSwitch) Set(level slog.Level, d time.Duration, who Actor) State {
	s.mu.Lock()
	from := s.Var.Level()
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	s.seq++
	s.end = time.Time{}
	now := s.clock.Now()
	s.Var.Set(level)
	if d > 0 && level != s.base {
		s.end = now.Add(d)
		seq := s.seq
		s.stop = s.clock.AfterFunc(d, func() { s.revert(seq) })
	}
	st := State{Level: level, Base: s.base, RevertAt: s.end}
	s.mu.Unlock()
	if audit := s.auditFunc(); audit != nil {
		audit(Change{At: now, Actor: who, From: from, To: level, For: d, Until: st.RevertAt})
	}
	return st
}

func (s *LevelSwitch) revert(seq int) {
	s.mu.Lock()
	if seq != s.seq {
		s.mu.Unlock()
		return
	}
	from := s.Var.Level()
	s.Var.Set(s.base)
	s.end, s.stop = time.Time{}, nil
	now := s.clock.Now()
	s.mu.Unlock()
	if audit := s.auditFunc(); audit != nil {
		audit(Change{At: now, From: from, To: s.base, Reverted: true})
	}
}
