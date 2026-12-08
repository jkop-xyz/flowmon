package ownlog

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// Redacted replaces the value of an attribute whose name says it is a secret.
const Redacted = "[redacted]"

// sensitiveNames are the words that mark an attribute as secret when its name contains
// one, ignoring case.
var sensitiveNames = []string{"password", "passwd", "secret", "token", "key", "authorization"}

// Sensitive reports whether an attribute with this name must be masked.
func Sensitive(name string) bool {
	n := strings.ToLower(name)
	for _, w := range sensitiveNames {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// mask returns a with secret values replaced, groups included. This is the one place
// secrets are kept out of logs: every record and every With attribute goes through it
// before any output sees it.
func mask(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Value.Kind() == slog.KindGroup {
		group := a.Value.Group()
		out := make([]slog.Attr, len(group))
		for i, g := range group {
			out[i] = mask(g)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	}
	if Sensitive(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	return a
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
	attrs  []slog.Attr
	inner  slog.Handler
}

type core struct {
	level *slog.LevelVar
	ring  *Ring
	host  string
	sink  atomic.Pointer[sinkBox]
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
	h.c.sink.Store(&sinkBox{s})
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
func (h *Handler) Detach() { h.c.sink.Store(nil) }

// Dropped is how many records the Log Store's queue turned away.
func (h *Handler) Dropped() int64 { return h.c.dropped.Load() }

func (h *Handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.c.level.Level() }

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	masked := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		masked[i] = mask(a)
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
		a = mask(a)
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
	if c, ok := line.Fields["component"]; ok {
		line.App = c
		delete(line.Fields, "component")
	}
	h.c.ring.Add(line)
	if b := h.c.sink.Load(); b != nil && line.App != LogsComponent {
		if b.s.Append(logstore.FlowmonSource, []logstore.LogLine{line}) != nil {
			h.c.dropped.Add(1)
		}
	}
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
