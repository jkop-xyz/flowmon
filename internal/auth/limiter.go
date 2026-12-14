package auth

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Limiter limits failed attempts per key, such as a client source or an account.
// After MaxFailures within Window, attempts are refused until the oldest failure ages
// out. It counts at most MaxKeys keys: when it is full, recording a new key drops
// another one, so a flood of new keys never refuses anyone else. It is safe for
// concurrent use.
type Limiter struct {
	MaxFailures int
	Window      time.Duration
	MaxKeys     int

	mu       sync.Mutex
	failures map[string][]time.Time
	swept    time.Time
}

// NewLimiter returns a Limiter allowing max failures per window.
func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{MaxFailures: max, Window: window, MaxKeys: maxKeys, failures: map[string][]time.Time{}}
}

// maxKeys bounds memory under a flood of distinct keys.
const maxKeys = 10_000

// SourceKey is the key a client address is limited under: an IPv4 address on its
// own, an IPv6 address by its /64, since one subscriber usually holds a whole /64.
func SourceKey(addr netip.Addr) string {
	addr = addr.Unmap()
	if !addr.Is6() {
		return addr.String()
	}
	p, _ := addr.Prefix(64)
	return p.String()
}

// UsernameKey is the key a username is limited under: the App Store matches usernames
// case-insensitively and ignores surrounding spaces, so the limit does too.
func UsernameKey(username string) string { return strings.ToLower(strings.TrimSpace(username)) }

func (l *Limiter) prune(key string, now time.Time) []time.Time {
	kept := l.failures[key][:0]
	for _, t := range l.failures[key] {
		if now.Sub(t) < l.Window {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.failures, key)
		return nil
	}
	l.failures[key] = kept
	return kept
}

// makeRoom lets key be recorded: when key is new and the map is full, expired keys are
// swept, at most once a second so a flood can't make every attempt walk the map, and
// if it is still full one other key is dropped. Map order is random, so which one is
// left to chance.
func (l *Limiter) makeRoom(key string, now time.Time) {
	if _, ok := l.failures[key]; ok || len(l.failures) < l.MaxKeys {
		return
	}
	if now.Sub(l.swept) >= time.Second {
		l.swept = now
		for k := range l.failures {
			l.prune(k, now)
		}
	}
	for k := range l.failures {
		if len(l.failures) < l.MaxKeys {
			return
		}
		delete(l.failures, k)
	}
}

// allowed is Allowed with l.mu held.
func (l *Limiter) allowed(key string, now time.Time) (bool, time.Duration) {
	f := l.prune(key, now)
	if len(f) < l.MaxFailures {
		return true, 0
	}
	return false, l.Window - now.Sub(f[0])
}

// Allowed reports whether another attempt is allowed, and if not, when it will be.
func (l *Limiter) Allowed(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.allowed(key, now)
}

// Fail records a failed attempt.
func (l *Limiter) Fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.prune(key, now)
	l.makeRoom(key, now)
	l.failures[key] = append(f, now)
}

// Reserve is Allowed that also counts the attempt as failed straight away, so attempts
// made at the same time can't all pass before any of them is recorded. A wrong attempt
// keeps its reservation; a right one calls Reset, and one that couldn't be decided,
// such as during an outage, calls Refund.
func (l *Limiter) Reserve(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ok, wait := l.allowed(key, now)
	if ok {
		l.makeRoom(key, now)
		l.failures[key] = append(l.failures[key], now)
	}
	return ok, wait
}

// Refund takes back an attempt Reserve counted at now.
func (l *Limiter) Refund(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.failures[key]
	for i := len(f) - 1; i >= 0; i-- {
		if f[i].Equal(now) {
			f = append(f[:i], f[i+1:]...)
			break
		}
	}
	if len(f) == 0 {
		delete(l.failures, key)
		return
	}
	l.failures[key] = f
}

// Reset clears a key after a successful login.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}

// limit is one count an attempt is held to: key on l.
type limit struct {
	l   *Limiter
	key string
}

// attempt is one try at a credential, counted against every limit it was reserved on.
type attempt struct {
	now    time.Time
	limits []limit
}

// reserve counts the attempt against each of limits. If one refuses, every limit the
// attempt was counted against so far is refunded, and the refusal is returned.
func (a *attempt) reserve(limits ...limit) error {
	for _, lim := range limits {
		if ok, wait := lim.l.Reserve(lim.key, a.now); !ok {
			a.refund()
			return RateLimitError{wait}
		}
		a.limits = append(a.limits, lim)
	}
	return nil
}

// tryReserve counts the attempt against lim if lim allows it, and reports whether it
// did. A refusal takes nothing back from the limits reserved before.
func (a *attempt) tryReserve(lim limit) bool {
	if ok, _ := lim.l.Reserve(lim.key, a.now); !ok {
		return false
	}
	a.limits = append(a.limits, lim)
	return true
}

// refund takes the attempt back from every limit, for one that couldn't be decided.
func (a *attempt) refund() {
	for _, lim := range a.limits {
		lim.l.Refund(lim.key, a.now)
	}
	a.limits = nil
}

// succeeded clears every limit the attempt was counted against.
func (a *attempt) succeeded() {
	for _, lim := range a.limits {
		lim.l.Reset(lim.key)
	}
}

// spent reports whether the attempt used up the last try on any of its limits.
func (a *attempt) spent() bool {
	for _, lim := range a.limits {
		if spent(lim.l, lim.key, a.now) {
			return true
		}
	}
	return false
}
