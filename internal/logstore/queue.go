package logstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"
)

// ErrFull is what Queue.Append returns, wrapped in a *FullError, when the queue has no
// room. Receivers answer 503 with Retry-After (OTLP, journal) or stop reading (TCP syslog).
var ErrFull = errors.New("logstore: write queue is full")

// ErrTooLarge means one batch is larger than the whole queue, so waiting won't help.
var ErrTooLarge = errors.New("logstore: batch is larger than the write queue")

// ErrClosed means the queue is shutting down.
var ErrClosed = errors.New("logstore: write queue is closed")

// FullError is the typed "full" result.
type FullError struct {
	// RetryAfter is how long the sender should wait.
	RetryAfter time.Duration
	// Cause is set when the queue refuses because the Log Store itself is unavailable
	// (ErrUnavailable), not because it is full. Receivers answer both with 503 and
	// Retry-After, so senders keep their data and retry.
	Cause error
}

func (e *FullError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%v; retry in %s", e.Cause, e.RetryAfter)
	}
	return fmt.Sprintf("%v; retry in %s", ErrFull, e.RetryAfter)
}
func (e *FullError) Is(t error) bool {
	return (e.Cause == nil && t == ErrFull) || (e.Cause != nil && errors.Is(e.Cause, t))
}

// unavailableRetry is the Retry-After for a Log Store that could not be opened: it only
// comes back with a restart, so there is no use asking again at once.
const unavailableRetry = 30 * time.Second

// QueueOptions configure a Queue.
type QueueOptions struct {
	// Capacity is the most lines held, queued or being written. 0 means 100,000.
	Capacity int
	// BatchLines is about how many lines the writer hands the engine at once. 0 means 5,000.
	BatchLines int
	// RetryAfter is what a *FullError tells senders. 0 means 2 seconds.
	RetryAfter time.Duration
	// RetentionDays is how many days of logs are kept, as the Keeper reads it. A line
	// whose Time is older is filed at its Received time. nil or 0 means no check.
	RetentionDays func() int
	Logger        *slog.Logger
	// Now is the clock, for tests.
	Now func() time.Time
}

// SourceCounts are the lines one Data Source has sent since Flowmon started.
type SourceCounts struct {
	// Accepted lines were queued; Refused were turned away because the queue was full.
	Accepted, Refused int64
	// Failed were accepted but the engine couldn't store them.
	Failed int64
}

// QueueStats is the queue's state.
type QueueStats struct {
	Queued, Capacity int
}

type entry struct {
	source string
	lines  []LogLine
}

// Queue is the one way into a Log Store: a bounded queue that one writer goroutine
// drains in batches. Append never waits for the engine.
type Queue struct {
	engine Engine
	opts   QueueOptions

	mu      sync.Mutex
	pending []entry
	queued  int // lines pending or being written
	counts  map[string]*SourceCounts
	closed  bool

	wake chan struct{}
	done chan struct{}
}

// NewQueue starts the writer for engine. Close it to stop.
func NewQueue(engine Engine, opts QueueOptions) *Queue {
	if opts.Capacity <= 0 {
		opts.Capacity = 100_000
	}
	if opts.BatchLines <= 0 {
		opts.BatchLines = 5_000
	}
	if opts.RetryAfter <= 0 {
		opts.RetryAfter = 2 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	q := &Queue{engine: engine, opts: opts, counts: map[string]*SourceCounts{},
		wake: make(chan struct{}, 1), done: make(chan struct{})}
	go q.write()
	return q
}

// Append queues a batch from a Data Source, all of it or none. It fills in what the
// sender left out: Received is now, Source is source, and a Time that is missing or more
// than a day ahead of now becomes Received. So does one older than the retention, which
// the Keeper would drop at its next run: a sender with a wrong clock (1970, or months
// behind) would otherwise create a day per distinct day it claims. Such a line keeps the
// sender's time in the field SenderTimeField. It returns at once: nil, a *FullError (which
// satisfies errors.Is(err, ErrFull)), ErrTooLarge, ErrClosed, or ErrInvalidLine.
func (q *Queue) Append(source string, lines []LogLine) error {
	if len(lines) == 0 {
		return nil
	}
	now := q.opts.Now().UTC()
	batch := make([]LogLine, len(lines))
	for i, l := range lines {
		if !l.Severity.Valid() {
			return fmt.Errorf("%w: severity %d", ErrInvalidLine, l.Severity)
		}
		l.Source, l.Received = source, now
		switch {
		case l.Time.IsZero():
			l.Time = now
		case l.Time.After(now.Add(24*time.Hour)) || q.tooOld(l.Time, now):
			l.Fields = maps.Clone(l.Fields)
			if l.Fields == nil {
				l.Fields = map[string]string{}
			}
			l.Fields[SenderTimeField] = l.Time.UTC().Format(time.RFC3339Nano)
			l.Time = now
		}
		batch[i] = l
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrClosed
	}
	c := q.counts[source]
	if c == nil {
		c = &SourceCounts{}
		q.counts[source] = c
	}
	if u, ok := q.engine.(interface{ Unavailable() error }); ok && u.Unavailable() != nil {
		// Nothing can be stored, so nothing is accepted: the sender keeps the lines.
		c.Refused += int64(len(batch))
		return &FullError{RetryAfter: unavailableRetry, Cause: u.Unavailable()}
	}
	switch {
	case len(batch) > q.opts.Capacity:
		c.Refused += int64(len(batch))
		return ErrTooLarge
	case q.queued+len(batch) > q.opts.Capacity:
		c.Refused += int64(len(batch))
		return &FullError{RetryAfter: q.opts.RetryAfter}
	}
	c.Accepted += int64(len(batch))
	q.queued += len(batch)
	q.pending = append(q.pending, entry{source, batch})
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}

// SenderTimeField holds the sender's own time of a line the Queue filed under Received.
const SenderTimeField = "sender_time"

// tooOld reports whether t is on a day the Keeper's retention would already drop.
func (q *Queue) tooOld(t, now time.Time) bool {
	if q.opts.RetentionDays == nil {
		return false
	}
	keep := q.opts.RetentionDays()
	if keep <= 0 {
		return false
	}
	return !Day(t).Add(24 * time.Hour).After(now.Add(-time.Duration(keep) * 24 * time.Hour))
}

// Stats says how full the queue is.
func (q *Queue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return QueueStats{Queued: q.queued, Capacity: q.opts.Capacity}
}

// Counts returns what each Data Source has sent.
func (q *Queue) Counts() map[string]SourceCounts {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make(map[string]SourceCounts, len(q.counts))
	for k, v := range q.counts {
		out[k] = *v
	}
	return out
}

// Close stops accepting, writes what is queued, and waits for the writer.
func (q *Queue) Close(ctx context.Context) error {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		close(q.wake)
	}
	q.mu.Unlock()
	select {
	case <-q.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Flush waits until everything queued so far is written. For tests and shutdown.
func (q *Queue) Flush(ctx context.Context) error {
	for {
		if q.Stats().Queued == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// write is the single writer. It takes whole entries up to about BatchLines, writes
// them in one engine call, and only then frees their room in the queue.
func (q *Queue) write() {
	defer close(q.done)
	for {
		q.mu.Lock()
		if len(q.pending) == 0 {
			closed := q.closed
			q.mu.Unlock()
			if closed {
				return
			}
			<-q.wake
			continue
		}
		var take []entry
		n := 0
		for len(q.pending) > 0 && (n == 0 || n+len(q.pending[0].lines) <= q.opts.BatchLines) {
			take = append(take, q.pending[0])
			n += len(q.pending[0].lines)
			q.pending = q.pending[1:]
		}
		q.mu.Unlock()

		batch := make([]LogLine, 0, n)
		for _, e := range take {
			batch = append(batch, e.lines...)
		}
		err := q.engine.Append(context.Background(), batch)
		if err != nil {
			q.opts.Logger.Error("writing logs to the Log Store", "err", err, "lines", n)
		}
		q.mu.Lock()
		q.queued -= n
		if err != nil {
			for _, e := range take {
				q.counts[e.source].Failed += int64(len(e.lines))
			}
		}
		q.mu.Unlock()
	}
}
