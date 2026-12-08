package ownlog

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// DefaultRingSize is how many records the ring buffer holds (#219 suggested about 20,000).
// Measured at 14 MB of heap for 20,000 records with a 70-character message and four
// attributes. At Info that is days of an idle install; the Log Store keeps older records.
const DefaultRingSize = 20_000

// Ring is a fixed-size, in-memory buffer of Flowmon's own newest records. It needs no
// store, so the System logs page works when the Log Store is broken.
type Ring struct {
	mu    sync.RWMutex
	buf   []logstore.LogLine
	total uint64 // records ever appended; record n (1-based) sits at buf[(n-1)%len]
	boot  int64  // makes cursors from an earlier run recognisable
}

// NewRing makes a ring holding size records.
func NewRing(size int) *Ring {
	if size < 1 {
		size = DefaultRingSize
	}
	return &Ring{buf: make([]logstore.LogLine, size), boot: time.Now().UnixNano()}
}

// Size is the ring's capacity.
func (r *Ring) Size() int { return len(r.buf) }

// Len is how many records it holds now.
func (r *Ring) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return int(min(r.total, uint64(len(r.buf))))
}

// Add appends a record, dropping the oldest when full.
func (r *Ring) Add(l logstore.LogLine) {
	r.mu.Lock()
	r.buf[r.total%uint64(len(r.buf))] = l
	r.total++
	r.mu.Unlock()
}

// Snapshot returns the records oldest first.
func (r *Ring) Snapshot() []logstore.LogLine {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]logstore.LogLine, 0, len(r.buf))
	for n := r.oldest(); n <= r.total; n++ {
		out = append(out, r.at(n))
	}
	return out
}

// Oldest returns the time of the oldest record, and false when the ring is empty.
func (r *Ring) Oldest() (time.Time, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.total == 0 {
		return time.Time{}, false
	}
	return r.at(r.oldest()).Time, true
}

// Wrapped reports whether records have been dropped to make room.
func (r *Ring) Wrapped() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.total > uint64(len(r.buf))
}

func (r *Ring) oldest() uint64 {
	if r.total > uint64(len(r.buf)) {
		return r.total - uint64(len(r.buf)) + 1
	}
	return 1
}

func (r *Ring) at(n uint64) logstore.LogLine { return r.buf[(n-1)%uint64(len(r.buf))] }

func (r *Ring) cursor(n uint64) logstore.Cursor {
	return logstore.Cursor(fmt.Sprintf("r%d.%d", r.boot, n))
}

// parse reads a cursor made by this ring; a cursor from an earlier run reads as 0.
func (r *Ring) parse(c logstore.Cursor) (uint64, error) {
	s, ok := strings.CutPrefix(string(c), "r")
	if !ok {
		return 0, logstore.ErrBadCursor
	}
	boot, n, ok := strings.Cut(s, ".")
	if !ok {
		return 0, logstore.ErrBadCursor
	}
	b, err1 := strconv.ParseInt(boot, 10, 64)
	v, err2 := strconv.ParseUint(n, 10, 64)
	if err1 != nil || err2 != nil {
		return 0, logstore.ErrBadCursor
	}
	if b != r.boot {
		return 0, nil
	}
	return v, nil
}

// Search returns the matching records newest first. Next is empty when the ring has no
// older ones.
func (r *Ring) Search(_ context.Context, f logstore.Filter, page logstore.Cursor) (logstore.Page, error) {
	if err := f.Validate(); err != nil {
		return logstore.Page{}, err
	}
	m := newMatcher(f)
	r.mu.RLock()
	defer r.mu.RUnlock()
	start := r.total
	if page != "" {
		n, err := r.parse(page)
		if err != nil {
			return logstore.Page{}, err
		}
		start = min(n, r.total)
	}
	limit := f.PageSize()
	var out logstore.Page
	n := start
	for ; n >= r.oldest() && n >= 1; n-- {
		out.Scanned++
		l := r.at(n)
		if !m.match(l) {
			continue
		}
		if len(out.Lines) == limit {
			out.Next = r.cursor(n)
			return out, nil
		}
		out.Lines = append(out.Lines, l)
	}
	return out, nil
}

// Tail follows the ring: with no after, the newest page of matching records, oldest
// first; then the matching ones that arrived after the cursor.
func (r *Ring) Tail(_ context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error) {
	if err := f.Validate(); err != nil {
		return logstore.TailPage{}, err
	}
	m := newMatcher(f)
	r.mu.RLock()
	defer r.mu.RUnlock()
	limit := f.PageSize()
	if after == "" {
		var rev []logstore.LogLine
		for n := r.total; n >= r.oldest() && n >= 1 && len(rev) < limit; n-- {
			if l := r.at(n); m.match(l) {
				rev = append(rev, l)
			}
		}
		slices.Reverse(rev)
		return logstore.TailPage{Lines: rev, Next: r.cursor(r.total)}, nil
	}
	n, err := r.parse(after)
	if err != nil {
		return logstore.TailPage{}, err
	}
	var out logstore.TailPage
	last := n
	for i := max(n+1, r.oldest()); i <= r.total && len(out.Lines) < limit; i++ {
		last = i
		if l := r.at(i); m.match(l) {
			out.Lines = append(out.Lines, l)
		}
	}
	if last < n {
		last = n
	}
	out.Next = r.cursor(last)
	return out, nil
}

// Facets counts the values of Hosts and Apps (the components) among the matching records.
func (r *Ring) Facets(_ context.Context, f logstore.Filter, perFacet int) (logstore.Facets, error) {
	if err := f.Validate(); err != nil {
		return logstore.Facets{}, err
	}
	count := func(without func(*logstore.Filter), value func(logstore.LogLine) string) []logstore.Facet {
		g := f
		without(&g)
		m := newMatcher(g)
		counts := map[string]int64{}
		r.mu.RLock()
		for n := r.oldest(); n <= r.total && n >= 1; n++ {
			if l := r.at(n); m.match(l) && value(l) != "" {
				counts[value(l)]++
			}
		}
		r.mu.RUnlock()
		out := make([]logstore.Facet, 0, len(counts))
		for v, c := range counts {
			out = append(out, logstore.Facet{Value: v, Count: c})
		}
		slices.SortFunc(out, func(a, b logstore.Facet) int {
			if a.Count != b.Count {
				return int(b.Count - a.Count)
			}
			return strings.Compare(a.Value, b.Value)
		})
		if len(out) > perFacet {
			out = out[:perFacet]
		}
		return out
	}
	return logstore.Facets{
		Sources:    count(func(g *logstore.Filter) { g.Sources = nil }, func(l logstore.LogLine) string { return l.Source }),
		Hosts:      count(func(g *logstore.Filter) { g.Hosts = nil }, func(l logstore.LogLine) string { return l.Host }),
		Apps:       count(func(g *logstore.Filter) { g.Apps = nil }, func(l logstore.LogLine) string { return l.App }),
		Units:      []logstore.Facet{},
		Containers: []logstore.Facet{},
	}, nil
}

// matcher is logstore.Filter over one line, with the regex compiled once.
type matcher struct {
	f  logstore.Filter
	re *regexp.Regexp
	lc string
}

func newMatcher(f logstore.Filter) matcher {
	m := matcher{f: f, lc: strings.ToLower(f.Text)}
	if f.Regex != "" {
		m.re = regexp.MustCompile(f.Regex) // Validate has accepted it
	}
	return m
}

func (m matcher) match(l logstore.LogLine) bool {
	f := m.f
	in := func(vals []string, v string) bool { return len(vals) == 0 || slices.Contains(vals, v) }
	t := l.Time.Truncate(time.Microsecond)
	if (!f.From.IsZero() && t.Before(f.From)) || (!f.To.IsZero() && !t.Before(f.To)) {
		return false
	}
	if !in(f.Sources, l.Source) || !in(f.Hosts, l.Host) || !in(f.Apps, l.App) || !in(f.Units, l.Unit) || !in(f.Containers, l.Container) {
		return false
	}
	if slices.Contains(f.ExcludeSources, l.Source) || (f.AtLeast != nil && l.Severity > *f.AtLeast) {
		return false
	}
	if m.re != nil && !m.re.MatchString(l.Message) {
		return false
	}
	if m.lc != "" && !strings.Contains(strings.ToLower(l.Message), m.lc) {
		return false
	}
	for k, v := range f.Fields {
		if got, ok := l.Fields[k]; !ok || got != v {
			return false
		}
	}
	return (f.TraceID == "" || l.TraceID == f.TraceID) && (f.SpanID == "" || l.SpanID == f.SpanID)
}
