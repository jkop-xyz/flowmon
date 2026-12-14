package syslogrecv

import (
	"net/netip"
	"sync"
	"time"
)

// limiter gives each sender address a token bucket of rate lines a second, with a burst of
// one second's worth, so that one noisy device can't use the whole Log Store queue.
type limiter struct {
	rate float64
	// maxSenders bounds the map: an allowlist of a whole network lets forged UDP sources
	// make a bucket each. Senders past it share one bucket (the zero address).
	maxSenders int

	mu sync.Mutex
	m  map[netip.Addr]*bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

// maxSenders is how many senders get a bucket of their own.
const maxSenders = 10_000

func newLimiter(rate float64) *limiter {
	return &limiter{rate: rate, maxSenders: maxSenders, m: map[netip.Addr]*bucket{}}
}

// take refills the sender's bucket and removes one token. It must hold l.mu.
func (l *limiter) take(a netip.Addr, now time.Time) *bucket {
	a = canon(a)
	b := l.m[a]
	if b == nil && len(l.m) >= l.maxSenders {
		a = netip.Addr{}
		b = l.m[a]
	}
	if b == nil {
		b = &bucket{tokens: l.rate, at: now}
		l.m[a] = b
	}
	if d := now.Sub(b.at); d > 0 {
		b.tokens = min(l.rate, b.tokens+d.Seconds()*l.rate)
		b.at = now
	}
	return b
}

// allow reports whether a UDP datagram from a is within the limit. A datagram over it is
// dropped: UDP has nothing to slow down.
func (l *limiter) allow(a netip.Addr, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.take(a, now)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// reserve takes a token for a line from a TCP or TLS connection, and says how long the
// reader has to wait before reading on: the stream then arrives at the limit, and the
// sender's own buffer holds the rest.
func (l *limiter) reserve(a netip.Addr, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.take(a, now)
	b.tokens--
	if b.tokens >= 0 {
		return 0
	}
	return time.Duration(-b.tokens / l.rate * float64(time.Second))
}

// sweep forgets senders that have been quiet for a minute.
func (l *limiter) sweep(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for a, b := range l.m {
		if now.Sub(b.at) > time.Minute {
			delete(l.m, a)
		}
	}
}
