// Package logreceive is what the Data Source kinds that senders push logs to share
// (OTLP logs, Journal): a key per enabled Source, "last line received" health, and what
// to answer when the Log Store's queue refuses a batch.
package logreceive

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// KeyField is the setting that holds a Source's key.
const KeyField = "key"

// Sink takes batches of Log Lines. *logstore.Queue implements it.
type Sink interface {
	Append(source string, lines []logstore.LogLine) error
}

// Receivers are the enabled Sources of one kind. A Source has no work of its own to run:
// it is a key the receiver accepts while the Source is enabled, and a health that the
// receiver reports as lines arrive. A kind embeds *Receivers for Validate, Test and Run.
type Receivers struct {
	now func() time.Time

	mu      sync.Mutex
	running map[string]*Receiver
}

// New returns an empty set. now is the clock; nil means time.Now.
func New(now func() time.Time) *Receivers {
	if now == nil {
		now = time.Now
	}
	return &Receivers{now: now, running: map[string]*Receiver{}}
}

// Validate has nothing to add to the fields' own checks.
func (r *Receivers) Validate(datasource.Settings) error { return nil }

// Test has nothing to connect to: senders connect to Flowmon.
func (r *Receivers) Test(context.Context, datasource.Settings) (string, error) {
	return "Nothing to connect to: the sender connects to Flowmon. Send a line and \"Last line received\" shows it.", nil
}

// Run accepts the Source's key until ctx ends. A disabled or deleted Source isn't run,
// so its key stops working at once.
func (r *Receivers) Run(ctx context.Context, src datasource.Source, rep datasource.Reporter) {
	if src.Settings[KeyField] == "" {
		rep.Failed(fmt.Errorf("the Source has no key"))
		<-ctx.Done()
		return
	}
	run := &Receiver{ID: src.ID, keySum: sha256.Sum256([]byte(src.Settings[KeyField])), rep: rep}
	r.mu.Lock()
	r.running[src.ID] = run
	r.mu.Unlock()
	<-ctx.Done()
	r.mu.Lock()
	if r.running[src.ID] == run {
		delete(r.running, src.ID)
	}
	r.mu.Unlock()
}

// Authenticate finds the running Source whose key is token. It compares against every
// key, so the time taken doesn't say which prefix matched.
func (r *Receivers) Authenticate(token string) (*Receiver, bool) {
	if token == "" {
		return nil, false
	}
	sum := sha256.Sum256([]byte(token))
	r.mu.Lock()
	defer r.mu.Unlock()
	var found *Receiver
	for _, run := range r.running {
		if subtle.ConstantTimeCompare(sum[:], run.keySum[:]) == 1 {
			found = run
		}
	}
	return found, found != nil
}

// Now is the clock the receivers report with.
func (r *Receivers) Now() time.Time { return r.now() }

// Receiver is one enabled Source.
type Receiver struct {
	// ID is the Data Source's ID.
	ID     string
	keySum [sha256.Size]byte
	rep    datasource.Reporter

	mu     sync.Mutex
	recent []arrival
}

type arrival struct {
	at time.Time
	n  int
}

// rateWindow is what "lines per minute" counts over.
const rateWindow = time.Minute

// Received records n lines and reports them: last line received, and how many arrived
// in the last minute.
func (r *Receiver) Received(n int, now time.Time) {
	r.mu.Lock()
	r.recent = append(r.recent, arrival{now, n})
	total := 0
	keep := r.recent[:0]
	for _, a := range r.recent {
		if now.Sub(a.at) < rateWindow {
			keep = append(keep, a)
			total += a.n
		}
	}
	r.recent = keep
	r.mu.Unlock()
	r.rep.Succeeded(fmt.Sprintf("%d lines in the last minute", total))
}

// Refusal is how a receiver answers a batch the queue didn't take.
type Refusal struct {
	Status int
	// RetryAfter is the Retry-After header's seconds; 0 means none.
	RetryAfter int
	Message    string
	// Internal is set when the cause is Flowmon's, not the sender's, and should be logged.
	Internal bool
}

// RefusalFor maps an error from Sink.Append: 503 with Retry-After when the queue is full
// or closing, 413 for a batch larger than the whole queue, 500 for anything else.
func RefusalFor(err error) Refusal {
	var full *logstore.FullError
	switch {
	case errors.As(err, &full):
		return Refusal{http.StatusServiceUnavailable, max(1, int(math.Ceil(full.RetryAfter.Seconds()))), "Flowmon's log queue is full; retry later", false}
	case errors.Is(err, logstore.ErrTooLarge):
		return Refusal{http.StatusRequestEntityTooLarge, 0, "the request holds more lines than the log queue can ever hold; send smaller batches", false}
	case errors.Is(err, logstore.ErrClosed):
		return Refusal{http.StatusServiceUnavailable, 5, "Flowmon is shutting down", false}
	}
	return Refusal{http.StatusInternalServerError, 0, "could not queue the logs", true}
}

// SetRetryAfter adds the Retry-After header when the refusal has one.
func (f Refusal) SetRetryAfter(h http.Header) {
	if f.RetryAfter > 0 {
		h.Set("Retry-After", strconv.Itoa(f.RetryAfter))
	}
}
