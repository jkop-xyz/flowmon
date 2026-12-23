package logstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"time"
)

// Settler is an Engine that can look up what an Append that failed has stored.
type Settler interface {
	// StoredDays is the days of the batch with this ID that are stored. It is asked between
	// two tries of the batch, and fails when it can't be certain, for example because the
	// server still works on an earlier try.
	StoredDays(ctx context.Context, batchID string) ([]time.Time, error)
}

const (
	// cutAfter is how many tries in a row fail before the writer cuts batches, and how often
	// in a row a single line is refused before it is set aside.
	cutAfter = 3
	// giveUpAfter is how often a line set aside is tried again after others went in.
	giveUpAfter = 2
	// settleLimit is how long the writer waits for StoredDays.
	settleLimit = 10 * time.Second
)

// piece is lines that go to the engine in one Append.
type piece struct {
	id    string
	lines []LogLine
	// maybe is set once a try may have stored some of the lines.
	maybe bool
	// err is why the last try failed; nil before the first. refused is how many tries in a row
	// the engine answered with an error.
	err     error
	refused int
	// strikes is how often these lines were refused although others then went in.
	strikes int
}

// writer is the Queue's one writer goroutine. It tries the first piece of work until the
// engine takes it, always with the same batch ID, so a try that failed after the engine had
// stored the piece doesn't store it twice.
//
// Most failures have nothing to do with the lines: the server is away or broken, and the
// writer waits. But a batch can be too much for the server, and a line can be one it never
// takes. So after a few failed tries the writer halves the piece, and halves again, once it
// is certain which of the lines are stored: the halves have new IDs, and the engine would
// store them again. A single line that is refused is set aside for the ones behind it. If
// they go in, it is tried again, and dropped when that keeps happening. If nothing goes in,
// the engine is broken and every line waits.
type writer struct {
	q    *Queue
	work []*piece
	// aside is the lines that were refused singly. None of them is stored.
	aside        []LogLine
	asideStrikes int
	// failed is how many tries in a row failed in a way that can be due to the lines.
	failed int
	wait   time.Duration
	// closing is the Queue's until the writer has seen it closed.
	closing chan struct{}

	// since is when the engine began to fail, zero while it works, and said when the log last
	// said so: once a minute, not per try.
	since, said time.Time
}

func (q *Queue) write() {
	defer close(q.done)
	w := &writer{q: q, wait: retryFirst, closing: q.closing}
	for w.fill() && w.try() {
	}
}

// fill makes sure there is work, and waits for it. It returns false when the Queue is closed
// and empty.
func (w *writer) fill() bool {
	for len(w.work) == 0 {
		lines, closed := w.q.take()
		switch {
		case len(lines) > 0:
			w.push(lines, 0)
		case len(w.aside) > 0:
			// Nothing else to try, so nothing that says whether it is the lines or the engine.
			lines, w.aside = w.aside, nil
			w.push(lines, w.asideStrikes)
		case closed:
			return false
		default:
			<-w.q.wake
		}
	}
	return true
}

// push puts lines, none of which is stored, in front of the work.
func (w *writer) push(lines []LogLine, strikes int) {
	var ps []*piece
	for len(lines) > 0 {
		n := fit(lines, w.q.opts.BatchLines, w.q.opts.BatchBytes)
		ps = append(ps, &piece{id: newBatchID(), lines: lines[:n:n], strikes: strikes})
		lines = lines[n:]
	}
	w.work = append(ps, w.work...)
}

// halve replaces the first piece, of which nothing is stored, with its two halves.
func (w *writer) halve(p *piece) {
	n := len(p.lines) / 2
	w.work = w.work[1:]
	w.push(p.lines[n:], p.strikes)
	w.push(p.lines[:n:n], p.strikes)
}

// try hands the first piece to the engine, or cuts it when it has failed too often. It
// returns false when the Queue is closing and the engine still fails.
func (w *writer) try() bool {
	q, p := w.q, w.work[0]
	if w.failed >= cutAfter && p.err != nil && w.cut(p) {
		return true
	}
	q.mu.Lock()
	q.trying = time.Now()
	q.mu.Unlock()
	err := q.engine.Append(WithBatchID(q.ctx, p.id), p.lines)
	fails := err != nil && !errors.Is(err, ErrInvalidLine)
	q.mu.Lock()
	q.trying, q.retrying = time.Time{}, nil
	if fails {
		q.retrying = err
	}
	queued, closedAt := q.queued, q.closedAt
	q.mu.Unlock()

	if !fails {
		if !w.since.IsZero() && !w.said.Before(w.since) {
			q.opts.Logger.Info("the Log Store takes lines again", "after", time.Since(w.since).Round(time.Second), "queued", queued)
		}
		w.since, w.failed, w.wait = time.Time{}, 0, retryFirst
		switch {
		case err == nil:
			w.work = w.work[1:]
			q.finish(p.lines, false)
			if len(w.aside) > 0 {
				lines := w.aside
				w.aside = nil
				w.push(lines, w.asideStrikes+1)
			}
		case len(p.lines) > 1:
			w.halve(p) // one bad line stops the whole piece before any of it is sent
		default:
			w.drop(p, err)
		}
		return true
	}

	p.err = err
	p.refused++
	if errors.Is(err, ErrNoAnswer) {
		p.refused = 0
	}
	if errors.Is(err, ErrMaybeStored) {
		p.maybe = true
	}
	if errors.Is(err, ErrMaybeStored) || !errors.Is(err, ErrNoAnswer) {
		w.failed++
	}
	now := time.Now()
	if w.since.IsZero() {
		w.since = now
	}
	if now.Sub(w.said) >= sayEvery {
		w.said = now
		q.opts.Logger.Error("the Log Store doesn't take lines right now; they wait in the queue and are written once it does", "err", err, "queued", queued)
	}
	if q.ctx.Err() != nil || !closedAt.IsZero() && now.Sub(closedAt) >= closeRetry {
		return false
	}
	select {
	case <-time.After(w.wait):
		w.wait = min(2*w.wait, retryMost)
	case <-q.ctx.Done():
	case <-w.closing: // try at once, then go on from the shortest wait
		w.closing, w.wait = nil, retryFirst
	}
	return true
}

// cut takes out of the first piece what is stored, halves the rest, or sets a single line
// aside. It returns false, and changes nothing, when the piece has to be tried as it is.
func (w *writer) cut(p *piece) bool {
	q := w.q
	if q.unavailable() != nil || len(p.lines) == 1 && p.refused < cutAfter {
		return false // nothing says that it is due to these lines
	}
	if p.maybe {
		s, ok := q.engine.(Settler)
		if !ok {
			return false
		}
		ctx, cancel := context.WithTimeout(q.ctx, settleLimit)
		defer cancel()
		days, err := s.StoredDays(ctx, p.id)
		if err != nil {
			return false
		}
		if len(days) > 0 {
			var in, out []LogLine
			for _, l := range p.lines {
				if slices.ContainsFunc(days, Day(l.Time).Equal) {
					in = append(in, l)
				} else {
					out = append(out, l)
				}
			}
			w.work = w.work[1:]
			q.finish(in, false)
			w.push(out, p.strikes)
			return true
		}
	}
	switch {
	case len(p.lines) > 1:
		w.halve(p)
	case p.strikes >= giveUpAfter:
		w.drop(p, p.err)
	default:
		if len(w.aside) == 0 || p.strikes < w.asideStrikes {
			w.asideStrikes = p.strikes
		}
		w.aside = append(w.aside, p.lines...)
		w.work = w.work[1:]
	}
	return true
}

// drop gives up the first piece, which is one line.
func (w *writer) drop(p *piece, err error) {
	w.work = w.work[1:]
	w.q.finish(p.lines, true)
	w.q.opts.Logger.Error("the Log Store refuses a line, which is dropped", "source", p.lines[0].Source, "err", err)
}

// take removes the lines of the next batch from the queue. Their room is freed by finish.
func (q *Queue) take() (batch []LogLine, closed bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	room, size := q.opts.BatchLines, q.opts.BatchBytes
	for len(q.pending) > 0 && room > 0 {
		next := q.pending[0]
		n := fit(next, room, size)
		if len(batch) > 0 && n == 1 && memoryOf(next[0]) > size {
			break
		}
		for _, l := range next[:n] {
			size -= memoryOf(l)
		}
		batch, room = append(batch, next[:n]...), room-n
		clear(next[:n]) // let go of the lines
		if n < len(next) {
			q.pending[0] = next[n:]
			break
		}
		q.pending[0] = nil
		q.pending = q.pending[1:]
	}
	return batch, !q.closedAt.IsZero()
}

// finish frees the room of lines that are stored, or dropped.
func (q *Queue) finish(lines []LogLine, dropped bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, l := range lines {
		q.queued--
		q.bytes -= memoryOf(l)
		if dropped {
			if c := q.counts[l.Source]; c != nil { // nil after a Forget
				c.Failed++
			}
		}
	}
}

// fit is how many of the first lines make one batch: at most maxLines, and maxBytes of
// memory, but at least one line.
func fit(lines []LogLine, maxLines int, maxBytes int64) int {
	n := 0
	for n < len(lines) && n < maxLines {
		if maxBytes -= memoryOf(lines[n]); maxBytes < 0 && n > 0 {
			break
		}
		n++
	}
	return n
}

// newBatchID names one batch for WithBatchID.
func newBatchID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
