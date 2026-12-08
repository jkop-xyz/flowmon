package ownlog

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// Redacted replaces the value of an attribute whose name says it is a secret.
const Redacted = "[redacted]"

// sensitiveParts are the words that mark an attribute as secret when its name contains
// one, ignoring case; sensitiveWords mark it only as a whole word of the name, so "pass"
// catches "db_pass" and "passWord" but not "bypass".
var (
	sensitiveParts = []string{"password", "passwd", "passphrase", "secret", "token", "key", "authorization", "credential", "cookie"}
	sensitiveWords = []string{"pass", "pwd", "dsn", "community"}
)

// nameWords splits a name into lower-case words at anything that isn't a letter or digit
// and at camelCase boundaries: "dbPass" and "db_pass" are both "db", "pass".
func nameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range name {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return words
}

// Sensitive reports whether an attribute or group with this name must be masked.
func Sensitive(name string) bool {
	n := strings.ToLower(name)
	for _, w := range sensitiveParts {
		if strings.Contains(n, w) {
			return true
		}
	}
	for _, w := range nameWords(name) {
		if slices.Contains(sensitiveWords, w) {
			return true
		}
	}
	return false
}

// mask returns a with secret values replaced. This is the one place secrets are kept
// out of logs: every record and every With attribute goes through it before any output
// sees it. A secret-named attribute is replaced whatever its value is, a map or a struct
// too. Inside a group named like a secret, every attribute is replaced (inSecret). A
// map[string]string or map[string]any value under an innocent name is copied with its
// secret-named keys replaced.
//
// The limit: values are judged by the name they are logged under. A secret inside a
// string (a URL with a password, an error that quotes a header) or inside a struct under
// an innocent name is not found. Log such values under a secret-looking name or leave
// them out.
func mask(a slog.Attr, inSecret bool) slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Value.Kind() == slog.KindGroup {
		secret := inSecret || Sensitive(a.Key)
		group := a.Value.Group()
		out := make([]slog.Attr, len(group))
		for i, g := range group {
			out[i] = mask(g, secret)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	}
	if inSecret || Sensitive(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	if a.Value.Kind() == slog.KindAny {
		a.Value = slog.AnyValue(maskAny(a.Value.Any()))
	}
	return a
}

// maskAny copies a map with its secret-named keys replaced, to any depth of maps.
func maskAny(v any) any {
	switch m := v.(type) {
	case map[string]string:
		out := make(map[string]string, len(m))
		for k, x := range m {
			if Sensitive(k) {
				x = Redacted
			}
			out[k] = x
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(m))
		for k, x := range m {
			if Sensitive(k) {
				out[k] = Redacted
			} else {
				out[k] = maskAny(x)
			}
		}
		return out
	}
	return v
}

// Sink takes Flowmon's records for the Log Store; logstore.Queue is one.
type Sink interface {
	Append(source string, lines []logstore.LogLine) error
}

// LogsComponent is the component of the Log Store's own logs. They stay out of the Log
// Store, so a failing store can't feed itself with records about its failures.
const LogsComponent = "logs"

// Handler is the slog.Handler of Flowmon: it masks secrets, then writes each record to
// the wrapped handler (stdout), the ring buffer, and, once attached, the Log Store. The
// level is the LevelSwitch's, for all three.
type Handler struct {
	c      *core
	prefix string // group names joined with dots, for attribute keys in the log line
	// secretGroup is set once WithGroup opened a group named like a secret: everything
	// added after it is masked.
	secretGroup bool
	attrs       []slog.Attr
	inner       slog.Handler
}

type core struct {
	level *slog.LevelVar
	ring  *Ring
	host  string
	// emitMu makes "add to the ring and send to the sink" one step, and Attach's
	// "snapshot the ring and start sending" another, so a record is in the backlog or
	// sent directly, never both.
	emitMu sync.Mutex
	sink   *sinkBox
	// dropped counts records the Log Store queue refused.
	dropped atomic.Int64
}

type sinkBox struct{ s Sink }

// NewHandler wraps out, which should be built with the same level. host is the machine
// name put on every record; empty uses the OS hostname.
func NewHandler(out slog.Handler, level *slog.LevelVar, ring *Ring, host string) *Handler {
	if host == "" {
		host, _ = os.Hostname()
	}
	return &Handler{c: &core{level: level, ring: ring, host: host}, inner: out}
}

// Attach starts sending records to the Log Store, first the ones the ring already holds,
// so what Flowmon logged on the way up is kept too.
func (h *Handler) Attach(s Sink) {
	h.c.emitMu.Lock()
	defer h.c.emitMu.Unlock()
	h.c.sink = &sinkBox{s}
	var backlog []logstore.LogLine
	for _, l := range h.c.ring.Snapshot() {
		if l.App != LogsComponent {
			backlog = append(backlog, l)
		}
	}
	for len(backlog) > 0 {
		n := min(len(backlog), 1000)
		if err := s.Append(logstore.FlowmonSource, backlog[:n]); err != nil {
			h.c.dropped.Add(int64(len(backlog)))
			return
		}
		backlog = backlog[n:]
	}
}

// Detach stops sending to the Log Store, before it closes.
func (h *Handler) Detach() {
	h.c.emitMu.Lock()
	h.c.sink = nil
	h.c.emitMu.Unlock()
}

// Dropped is how many records the Log Store's queue turned away.
func (h *Handler) Dropped() int64 { return h.c.dropped.Load() }

func (h *Handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.c.level.Level() }

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	masked := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		masked[i] = mask(a, h.secretGroup)
	}
	n := *h
	n.inner = h.inner.WithAttrs(masked)
	n.attrs = append(append([]slog.Attr(nil), h.attrs...), prefixed(h.prefix, masked)...)
	return &n
}

func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	n := *h
	n.inner = h.inner.WithGroup(name)
	n.prefix = h.prefix + name + "."
	n.secretGroup = h.secretGroup || Sensitive(name)
	return &n
}

func prefixed(prefix string, attrs []slog.Attr) []slog.Attr {
	if prefix == "" {
		return attrs
	}
	out := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		a.Key = prefix + a.Key
		out[i] = a
	}
	return out
}

func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	m := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	var recAttrs []slog.Attr
	r.Attrs(func(a slog.Attr) bool {
		a = mask(a, h.secretGroup)
		m.AddAttrs(a)
		recAttrs = append(recAttrs, a)
		return true
	})
	err := h.inner.Handle(ctx, m)

	line := logstore.LogLine{
		Time: r.Time, Source: logstore.FlowmonSource, Host: h.c.host, App: "flowmon",
		Severity: severity(r.Level), Message: r.Message, Fields: map[string]string{},
	}
	if line.Time.IsZero() {
		line.Time = time.Now()
	}
	line.Received = line.Time
	for _, a := range append(append([]slog.Attr(nil), h.attrs...), prefixed(h.prefix, recAttrs)...) {
		flatten(a.Key, a.Value, line.Fields)
	}
	for k, v := range line.Fields {
		line.Fields[k] = clip(v, maxFieldBytes)
	}
	line.Message = clip(line.Message, maxMessageBytes)
	if c, ok := line.Fields["component"]; ok {
		line.App = c
		delete(line.Fields, "component")
	}
	h.c.emitMu.Lock()
	h.c.ring.Add(line)
	if b := h.c.sink; b != nil && line.App != LogsComponent {
		if b.s.Append(logstore.FlowmonSource, []logstore.LogLine{line}) != nil {
			h.c.dropped.Add(1)
		}
	}
	h.c.emitMu.Unlock()
	return err
}

func flatten(key string, v slog.Value, into map[string]string) {
	v = v.Resolve()
	if v.Kind() == slog.KindGroup {
		for _, a := range v.Group() {
			flatten(key+"."+a.Key, a.Value, into)
		}
		return
	}
	into[key] = fmt.Sprint(v.Any())
}

// severity maps slog's levels onto the syslog scale Log Lines use.
func severity(l slog.Level) logstore.Severity {
	switch {
	case l >= slog.LevelError:
		return logstore.Error
	case l >= slog.LevelWarn:
		return logstore.Warning
	case l >= slog.LevelInfo:
		return logstore.Info
	}
	return logstore.Debug
}

// clip shortens s to n bytes, at a character boundary, and says so.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…[truncated]"
}
