package ownlog

import (
	"context"
	"errors"
	"fmt"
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
// oldest ring record's time, so no record shows twice. f.Sources is set to Flowmon's.
func (h History) Search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (HistoryPage, error) {
	f.Sources, f.ExcludeSources = []string{logstore.FlowmonSource}, nil
	if rest, ok := strings.CutPrefix(string(page), "s"); ok {
		return h.searchStore(ctx, f, rest, f.PageSize())
	}
	p, err := h.Ring.Search(ctx, f, page)
	if err != nil || p.Next != "" || h.Store == nil {
		return HistoryPage{Page: p}, err
	}
	oldest, ok := h.Ring.Oldest()
	if !ok {
		return h.searchStore(ctx, f, fmt.Sprintf("%d|", time.Now().UnixMicro()), f.PageSize())
	}
	from := fmt.Sprintf("%d|", oldest.UnixMicro())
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

// searchStore reads the Log Store below the time in cur ("<micros>|<engine cursor>").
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
