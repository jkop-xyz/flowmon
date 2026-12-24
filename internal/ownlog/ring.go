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

// DefaultRingBytes caps the ring by the approximate size of what it holds, so records
// with large values can't pin memory: the oldest go first, whichever limit is hit.
const DefaultRingBytes = 16 << 20

// Limits on what one record keeps, so a stack trace or a pasted body can't fill the ring.
const (
	maxMessageBytes = 8 << 10
	maxFieldBytes   = 2 << 10
)

// lineBytes is the approximate memory of a record: its text and a fixed overhead.
func lineBytes(l logstore.LogLine) int {
	n := 300 + len(l.Message) + len(l.App) + len(l.Host) + len(l.Source) + len(l.Unit) + len(l.Container)
	for k, v := range l.Fields {
		n += len(k) + len(v) + 48
	}
	return n
}

// Ring is a fixed-size, in-memory buffer of Flowmon's own newest records. It needs no
// store, so the System logs page works when the Log Store is broken.
type Ring struct {
	mu       sync.RWMutex
	buf      []logstore.LogLine
	total    uint64 // records ever appended; record n (1-based) sits at buf[(n-1)%len]
	first    uint64 // the oldest record still held
	bytes    int    // approximate size of what is held
	maxBytes int
	boot     int64 // makes cursors from an earlier run recognisable
}

// NewRing makes a ring holding size records, and at most DefaultRingBytes.
func NewRing(size int) *Ring { return NewRingBytes(size, DefaultRingBytes) }

// NewRingBytes makes a ring that also drops its oldest records to stay near maxBytes.
func NewRingBytes(size, maxBytes int) *Ring {
	if size < 1 {
		size = DefaultRingSize
	}
	if maxBytes < 1 {
		maxBytes = DefaultRingBytes
	}
	return &Ring{buf: make([]logstore.LogLine, size), first: 1, maxBytes: maxBytes, boot: time.Now().UnixNano()}
}

// Size is the ring's capacity.
func (r *Ring) Size() int { return len(r.buf) }

// Len is how many records it holds now.
func (r *Ring) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return int(r.total - r.first + 1)
}

// Add appends a record, dropping the oldest when the ring is full by count or by size.
func (r *Ring) Add(l logstore.LogLine) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for r.total-r.first+1 >= uint64(len(r.buf)) {
		r.evict()
	}
	r.buf[r.total%uint64(len(r.buf))] = l
	r.total++
	r.bytes += lineBytes(l)
	for r.bytes > r.maxBytes && r.first < r.total {
		r.evict()
	}
}

func (r *Ring) evict() {
	i := (r.first - 1) % uint64(len(r.buf))
	r.bytes -= lineBytes(r.buf[i])
	r.buf[i] = logstore.LogLine{}
	r.first++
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
	return r.first > 1
}

func (r *Ring) oldest() uint64 { return r.first }

func (r *Ring) at(n uint64) logstore.LogLine { return r.buf[(n-1)%uint64(len(r.buf))] }

// cursor marks record n, with its time, so a cursor that outlives the record (the ring
// wrapped, or Flowmon restarted) still says where in time the reader was.
func (r *Ring) cursor(n uint64) logstore.Cursor {
	var micros int64
	if n >= r.first && n <= r.total {
		micros = r.at(n).Time.UnixMicro()
	} else if n > r.total && r.total > 0 {
		micros = r.at(r.total).Time.UnixMicro()
	}
	return logstore.Cursor(fmt.Sprintf("r%d.%d.%d", r.boot, n, micros))
}

// parsedCursor is a ring cursor read back.
type parsedCursor struct {
	boot   int64
	seq    uint64
	micros int64
}

func parseRingCursor(c logstore.Cursor) (parsedCursor, error) {
	s, ok := strings.CutPrefix(string(c), "r")
	parts := strings.Split(s, ".")
	if !ok || len(parts) != 3 {
		return parsedCursor{}, logstore.ErrBadCursor
	}
	b, err1 := strconv.ParseInt(parts[0], 10, 64)
	v, err2 := strconv.ParseUint(parts[1], 10, 64)
	m, err3 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return parsedCursor{}, logstore.ErrBadCursor
	}
	return parsedCursor{b, v, m}, nil
}

// parse reads a cursor made by this ring. stale is set when the ring no longer holds the
// place it names: it is from an earlier run, or the ring has since dropped that record.
func (r *Ring) parse(c logstore.Cursor) (p parsedCursor, stale bool, err error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.parseLocked(c)
}

func (r *Ring) parseLocked(c logstore.Cursor) (p parsedCursor, stale bool, err error) {
	if p, err = parseRingCursor(c); err != nil {
		return p, false, err
	}
	return p, p.boot != r.boot || p.seq < r.first, nil
}

// Resolve reports whether a cursor can still be followed in the ring. When it can't, it
// returns the time the cursor was at, so the reader can continue in the Log Store.
func (r *Ring) Resolve(c logstore.Cursor) (stale bool, micros int64, err error) {
	p, stale, err := r.parse(c)
	return stale, p.micros, err
}

// AtMicro returns the records whose time is this microsecond.
func (r *Ring) AtMicro(micros int64) []logstore.LogLine {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []logstore.LogLine
	for n := r.total; n >= r.first && n >= 1; n-- {
		l := r.at(n)
		if t := l.Time.UnixMicro(); t == micros {
			out = append(out, l)
		} else if t < micros {
			break
		}
	}
	return out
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
		p, stale, err := r.parseLocked(page)
		if err != nil {
			return logstore.Page{}, err
		}
		if stale {
			return logstore.Page{}, nil // History continues below the cursor's time
		}
		start = min(p.seq, r.total)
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
	p, stale, err := r.parseLocked(after)
	if err != nil {
		return logstore.TailPage{}, err
	}
	n := p.seq
	if stale {
		n = 0 // a cursor of an earlier run, or one the ring has dropped past: start from what it holds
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
	// mention is logstore.MentionRegex of the filter's Mention.
	mention *regexp.Regexp
	// lc and anywhere are the filter's Text and Anywhere in lower case.
	lc, anywhere string
}

func newMatcher(f logstore.Filter) matcher {
	m := matcher{f: f, lc: strings.ToLower(f.Text), anywhere: strings.ToLower(f.Anywhere)}
	if f.Regex != "" {
		m.re = regexp.MustCompile(f.Regex) // Validate has accepted it
	}
	if f.Mention != "" {
		m.mention = regexp.MustCompile(logstore.MentionRegex(f.Mention))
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
	if slices.Contains(f.ExcludeSources, l.Source) || (f.AtLeast != nil && l.Severity > *f.AtLeast) || (f.AtMost != nil && l.Severity < *f.AtMost) {
		return false
	}
	if m.re != nil && !m.re.MatchString(l.Message) {
		return false
	}
	if m.lc != "" && !strings.Contains(strings.ToLower(l.Message), m.lc) {
		return false
	}
	if m.anywhere != "" && !l.Contains(m.anywhere) {
		return false
	}
	if !f.Origin.Matches(l) || !f.Mentions(l, m.mention) {
		return false
	}
	for k, v := range f.Fields {
		if got, ok := l.Fields[k]; !ok || got != v {
			return false
		}
	}
	return (f.TraceID == "" || l.TraceID == f.TraceID) && (f.SpanID == "" || l.SpanID == f.SpanID)
}
