package auth

import (
	"strings"
	"sync"
	"time"
)

// Limiter limits failed logins per key (client address, and separately username).
// After MaxFailures within Window, attempts are refused until the oldest failure ages
// out. It is safe for concurrent use.
type Limiter struct {
	MaxFailures int
	Window      time.Duration

	mu       sync.Mutex
	failures map[string][]time.Time
	swept    time.Time
}

// NewLimiter returns a Limiter allowing max failures per window.
func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{MaxFailures: max, Window: window, failures: map[string][]time.Time{}}
}

// maxKeys bounds memory under a flood of distinct keys.
const maxKeys = 10_000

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

// full reports whether key is new and there's no room to count it. Expired keys are
// swept first, at most once a second so a flood can't make every check walk the map.
func (l *Limiter) full(key string, now time.Time) bool {
	if _, ok := l.failures[key]; ok || len(l.failures) < maxKeys {
		return false
	}
	if now.Sub(l.swept) >= time.Second {
		l.swept = now
		for k := range l.failures {
			l.prune(k, now)
		}
	}
	return len(l.failures) >= maxKeys
}

// allowed is Allowed with l.mu held. A key that can't be counted is refused.
func (l *Limiter) allowed(key string, now time.Time) (bool, time.Duration) {
	if l.full(key, now) {
		return false, l.Window
	}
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
	if l.full(key, now) {
		return
	}
	l.failures[key] = append(l.prune(key, now), now)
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
