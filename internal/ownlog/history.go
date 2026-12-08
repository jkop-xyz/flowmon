package ownlog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// History is what the System logs page reads: the ring buffer, then, for anything older
// than the ring holds, the Flowmon source in the Log Store. The ring is complete for its
// span, so a broken Log Store only shortens the history.
type History struct {
	Ring *Ring
	// Store is the Log Store engine; nil when there is none.
	Store logstore.Engine
}

// HistoryPage is a Search result, and the reason the Log Store part is missing, if it is.
type HistoryPage struct {
	logstore.Page
	StoreErr error
}

// Search pages newest first through the ring, then continues into the Log Store from the
// oldest ring record's time, so nothing shows twice. f.Sources is set to Flowmon's.
//
// A ring cursor carries the time of the record it points at. When the ring no longer
// holds that place (it wrapped past it, or Flowmon restarted), the search continues in
// the Log Store from that time down: nothing newer shows up again. A record of the cursor's
// own microsecond that was already shown may show once more.
func (h History) Search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (HistoryPage, error) {
	f.Sources, f.ExcludeSources = []string{logstore.FlowmonSource}, nil
	if rest, ok := strings.CutPrefix(string(page), "s"); ok {
		return h.searchStore(ctx, f, rest, f.PageSize())
	}
	if page != "" {
		stale, micros, err := h.Ring.Resolve(page)
		if err != nil {
			return HistoryPage{}, err
		}
		if stale {
			// The cursor names the next record to show, so its own microsecond is included.
			return h.searchStore(ctx, f, fmt.Sprintf("%d|", micros+1), f.PageSize())
		}
	}
	p, err := h.Ring.Search(ctx, f, page)
	if err != nil || p.Next != "" || h.Store == nil {
		return HistoryPage{Page: p}, err
	}
	// The store is read up to and including the ring's oldest microsecond, so records
	// that share it with the oldest ring record aren't lost; those the ring holds are
	// dropped by identity.
	var bound int64
	if oldest, ok := h.Ring.Oldest(); ok {
		bound = oldest.UnixMicro() + 1
	} else {
		bound = time.Now().UnixMicro() + 1
	}
	from := fmt.Sprintf("%d|", bound)
	if len(p.Lines) >= f.PageSize() {
		// The page is full; the Log Store is what comes next.
		p.Next = logstore.Cursor("s" + from)
		return HistoryPage{Page: p}, nil
	}
	more, err := h.searchStore(ctx, f, from, f.PageSize()-len(p.Lines))
	more.Lines = append(p.Lines, more.Lines...)
	more.Scanned += p.Scanned
	return more, err
}

// identity is what makes a record the same one in the ring and in the Log Store: its
// time, component, level, message and fields.
func identity(l logstore.LogLine) string {
	keys := make([]string, 0, len(l.Fields))
	for k := range l.Fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%s|%d|%s", l.Time.UnixMicro(), l.App, l.Severity, l.Message)
	for _, k := range keys {
		fmt.Fprintf(&b, "|%s=%s", k, l.Fields[k])
	}
	return b.String()
}

func identities(ls []logstore.LogLine) map[string]bool {
	out := make(map[string]bool, len(ls))
	for _, l := range ls {
		out[identity(l)] = true
	}
	return out
}

// searchStore reads the Log Store below the time in cur ("<micros>|<engine cursor>", the
// time excluded, so callers pass the microsecond after the last one they want). Lines the ring
// holds, at the last microsecond taken, are dropped: they are shown from the ring.
func (h History) searchStore(ctx context.Context, f logstore.Filter, cur string, limit int) (HistoryPage, error) {
	if h.Store == nil || limit <= 0 {
		return HistoryPage{}, nil
	}
	us, engineCur, ok := strings.Cut(cur, "|")
	micros, err := strconv.ParseInt(us, 10, 64)
	if !ok || err != nil {
		return HistoryPage{}, logstore.ErrBadCursor
	}
	to := time.UnixMicro(micros).UTC()
	if f.To.IsZero() || f.To.After(to) {
		f.To = to
	}
	f.Limit = limit
	p, err := h.Store.Search(ctx, f, logstore.Cursor(engineCur))
	switch {
	case errors.Is(err, logstore.ErrBadCursor), errors.Is(err, logstore.ErrBadFilter):
		return HistoryPage{}, err
	case err != nil:
		return HistoryPage{StoreErr: err}, nil
	}
	// Records of the last microsecond the search takes that the ring holds are the ring's.
	if skip := identities(h.Ring.AtMicro(micros - 1)); len(skip) > 0 {
		p.Lines = slices.DeleteFunc(p.Lines, func(l logstore.LogLine) bool { return skip[identity(l)] })
	}
	if p.Next != "" {
		p.Next = logstore.Cursor(fmt.Sprintf("s%d|%s", micros, p.Next))
	}
	return HistoryPage{Page: p}, nil
}

// Tail follows the ring.
func (h History) Tail(ctx context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error) {
	f.Sources, f.ExcludeSources = []string{logstore.FlowmonSource}, nil
	return h.Ring.Tail(ctx, f, after)
}

// Facets counts the ring's records.
func (h History) Facets(ctx context.Context, f logstore.Filter, perFacet int) (logstore.Facets, error) {
	f.Sources, f.ExcludeSources = []string{logstore.FlowmonSource}, nil
	return h.Ring.Facets(ctx, f, perFacet)
}
