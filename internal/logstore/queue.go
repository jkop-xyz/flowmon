package logstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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

// How the writer goes on while the engine fails for a reason that passes (ErrRetry).
var (
	// retryFirst is the wait before the first retry. Each one waits twice as long, up to
	// retryMost.
	retryFirst = 250 * time.Millisecond
	retryMost  = 5 * time.Second
	// closeRetry is how long after Close a failing engine is still tried.
	closeRetry = 3 * time.Second
	// closeGrace is how long a Close that ran out of time waits for the writer to notice.
	closeGrace = time.Second
)

// sayEvery is how often the log repeats that the engine is still failing.
const sayEvery = 5 * time.Minute

// QueueOptions configure a Queue.
type QueueOptions struct {
	// Capacity is the most lines held, queued or being written. 0 means 100,000.
	Capacity int
	// MaxBytes is about how much memory those lines may take, since an outage of the
	// engine fills the queue and a line can be megabytes. 0 means 128 MiB.
	MaxBytes int64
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
	// Failed were accepted but the engine refused them for good.
	Failed int64
}

// QueueStats is the queue's state.
type QueueStats struct {
	Queued, Capacity int
	// Retrying is why the engine can't store lines right now, while the writer keeps a
	// batch and tries it again; nil otherwise.
	Retrying error
}

type entry struct {
	source string
	lines  []LogLine
	bytes  int64
}

// Queue is the one way into a Log Store: a bounded queue that one writer goroutine
// drains in batches. Append never waits for the engine.
//
// While the engine fails with ErrRetry the writer keeps its batch and tries again, so the
// queue fills up and Append refuses what no longer fits: the senders then keep their lines.
// A batch the engine refuses for any other reason is dropped, counted and logged, since it
// would otherwise hold up every line behind it for ever.
type Queue struct {
	engine Engine
	opts   QueueOptions

	mu       sync.Mutex
	pending  []entry
	queued   int   // lines pending or being written
	bytes    int64 // what they take, about
	counts   map[string]*SourceCounts
	retrying error
	closedAt time.Time // zero until Close

	wake    chan struct{}
	closing chan struct{}
	done    chan struct{}
	// ctx ends when a Close has run out of time, which breaks off the writer.
	ctx    context.Context
	cancel context.CancelFunc
}

// NewQueue starts the writer for engine. Close it to stop.
func NewQueue(engine Engine, opts QueueOptions) *Queue {
	if opts.Capacity <= 0 {
		opts.Capacity = 100_000
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 128 << 20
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
		wake: make(chan struct{}, 1), closing: make(chan struct{}), done: make(chan struct{})}
	q.ctx, q.cancel = context.WithCancel(context.Background())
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
	batch, size := make([]LogLine, len(lines)), int64(0)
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
		size += memoryOf(l)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closedAt.IsZero() {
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
	case q.queued+len(batch) > q.opts.Capacity, q.queued > 0 && q.bytes+size > q.opts.MaxBytes:
		c.Refused += int64(len(batch))
		return &FullError{RetryAfter: q.opts.RetryAfter}
	}
	c.Accepted += int64(len(batch))
	q.queued += len(batch)
	q.bytes += size
	q.pending = append(q.pending, entry{source, batch, size})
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

// memoryOf is about what l takes in memory: its text, and what holding it costs.
func memoryOf(l LogLine) int64 {
	n := 256 + len(l.Sender) + len(l.Host) + len(l.App) + len(l.Unit) + len(l.Container) + len(l.Message) + len(l.TraceID) + len(l.SpanID)
	for k, v := range l.Fields {
		n += 64 + len(k) + len(v)
	}
	return int64(n)
}

// Stats says how full the queue is, and whether the engine takes lines.
func (q *Queue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return QueueStats{Queued: q.queued, Capacity: q.opts.Capacity, Retrying: q.retrying}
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

// ErrLost means a Close ended with lines still in the queue, which are lost.
var ErrLost = errors.New("logstore: lines were not stored before the queue closed")

// Close stops accepting, writes what is queued, and waits for the writer until ctx ends. An
// engine that is failing is tried for a few seconds more and then given up on. An ErrLost
// says how many lines were left.
func (q *Queue) Close(ctx context.Context) error {
	q.mu.Lock()
	if q.closedAt.IsZero() {
		q.closedAt = time.Now()
		close(q.wake)
		close(q.closing)
	}
	q.mu.Unlock()
	select {
	case <-q.done:
	case <-ctx.Done():
		q.cancel()
		select {
		case <-q.done:
		case <-time.After(closeGrace):
		}
	}
	q.cancel()
	st := q.Stats()
	switch {
	case st.Queued == 0:
		return nil
	case st.Retrying != nil:
		return fmt.Errorf("%w: %d lines, because %w", ErrLost, st.Queued, st.Retrying)
	}
	return fmt.Errorf("%w: %d lines, because time ran out", ErrLost, st.Queued)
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
	var o outage
	for {
		q.mu.Lock()
		if len(q.pending) == 0 {
			closed := !q.closedAt.IsZero()
			q.mu.Unlock()
			if closed {
				return
			}
			<-q.wake
			continue
		}
		var take []entry
		n, size := 0, int64(0)
		for len(q.pending) > 0 && (n == 0 || n+len(q.pending[0].lines) <= q.opts.BatchLines) {
			take = append(take, q.pending[0])
			n += len(q.pending[0].lines)
			size += q.pending[0].bytes
			q.pending[0] = entry{} // let go of its lines
			q.pending = q.pending[1:]
		}
		q.mu.Unlock()

		batch := make([]LogLine, 0, n)
		for _, e := range take {
			batch = append(batch, e.lines...)
		}
		err := q.store(batch, &o)
		if errors.Is(err, ErrRetry) || err != nil && q.ctx.Err() != nil {
			return // closing, with the engine still away or the time up: Close says what is left
		}
		if err != nil {
			q.opts.Logger.Error("the Log Store refused lines, which are dropped", "err", err, "lines", n)
		}
		q.mu.Lock()
		q.queued -= n
		q.bytes -= size
		if err != nil {
			for _, e := range take {
				q.counts[e.source].Failed += int64(len(e.lines))
			}
		}
		q.mu.Unlock()
	}
}

// outage is what the writer remembers about the engine failing, so that its log says it
// once and not per try or per batch.
type outage struct {
	since time.Time // zero while the engine works
	said  time.Time // when the log last said so
}

// store hands batch to the engine until it takes it or refuses it for good. Every try has
// the same batch ID, so a try that failed after the engine stored the batch doesn't store
// it twice. It returns an ErrRetry only once the Queue is closing.
func (q *Queue) store(batch []LogLine, o *outage) error {
	ctx := WithBatchID(q.ctx, newBatchID())
	closing := q.closing
	for wait := retryFirst; ; wait = min(2*wait, retryMost) {
		err := q.engine.Append(ctx, batch)
		q.mu.Lock()
		q.retrying = nil
		if errors.Is(err, ErrRetry) {
			q.retrying = err
		}
		queued, closedAt := q.queued, q.closedAt
		q.mu.Unlock()
		if !errors.Is(err, ErrRetry) {
			if !o.since.IsZero() && !o.said.Before(o.since) {
				q.opts.Logger.Info("the Log Store takes lines again", "after", time.Since(o.since).Round(time.Second), "queued", queued)
			}
			o.since = time.Time{}
			return err
		}
		now := time.Now()
		if o.since.IsZero() {
			o.since = now
		}
		if now.Sub(o.said) >= sayEvery {
			o.said = now
			q.opts.Logger.Error("the Log Store can't take lines right now; they wait in the queue and are written once it can", "err", err, "queued", queued)
		}
		if q.ctx.Err() != nil || !closedAt.IsZero() && now.Sub(closedAt) >= closeRetry {
			return err
		}
		select {
		case <-time.After(wait):
		case <-q.ctx.Done():
		case <-closing: // try at once, then go on from the shortest wait
			closing, wait = nil, retryFirst/2
		}
	}
}

// newBatchID names one batch for WithBatchID.
func newBatchID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
