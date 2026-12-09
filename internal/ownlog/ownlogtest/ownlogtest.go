// Package ownlogtest gives a test a logger that is Flowmon's real handler capturing into
// a ring, and fails the test when a known secret reaches any record.
package ownlogtest

import (
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/ownlog"
)

// Secret is the known secret tests put wherever a real secret would go: a password, a
// token, a key. It must never show up in a captured record.
const Secret = "s3cr3t-canary-7f3a9c"

// Logger returns a debug-level logger through the real ownlog.Handler. At the end of the
// test it fails if Secret appears in any captured record (message or attributes) or in
// the text the wrapped handler wrote.
func Logger(t testing.TB) *slog.Logger {
	t.Helper()
	l, ring, out := New()
	t.Cleanup(func() { AssertNoSecret(t, ring, out.String()) })
	return l
}

// New is Logger without the check: the logger, the ring it captures into, and what the
// text handler wrote.
func New() (*slog.Logger, *ownlog.Ring, *Output) {
	out := &Output{}
	lv := new(slog.LevelVar)
	lv.Set(slog.LevelDebug)
	ring := ownlog.NewRing(10_000)
	h := ownlog.NewHandler(slog.NewTextHandler(out, &slog.HandlerOptions{Level: lv}), lv, ring, "test")
	return slog.New(h), ring, out
}

// AssertNoSecret fails t if Secret is in a record of ring or in text.
func AssertNoSecret(t testing.TB, ring *ownlog.Ring, text string) {
	t.Helper()
	if strings.Contains(text, Secret) {
		t.Errorf("the secret reached the log output: %s", text)
	}
	for _, l := range ring.Snapshot() {
		if strings.Contains(l.Message, Secret) {
			t.Errorf("the secret is in a log message: %q", l.Message)
		}
		for k, v := range l.Fields {
			if strings.Contains(k, Secret) || strings.Contains(v, Secret) {
				t.Errorf("the secret is in log field %s of %q", k, l.Message)
			}
		}
	}
}

// Output is what the text handler wrote, safe to read while other goroutines log.
type Output struct {
	mu sync.Mutex
	b  strings.Builder
}

func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *Output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}
