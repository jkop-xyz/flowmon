// Package logreceive is what the Data Source kinds that senders push logs to share
// (OTLP logs, Journal): a key per enabled Source, "last line received" health, and what
// to answer when the Log Store's queue refuses a batch.
package logreceive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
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

// Offer appends lines to sink for a sender that keeps them and tries again itself while the
// queue is full, so that waiting isn't counted as lines refused. One that gives up makes
// its last try with Append.
func Offer(sink Sink, source string, lines []logstore.LogLine) error {
	if o, ok := sink.(interface {
		Offer(source string, lines []logstore.LogLine) error
	}); ok {
		return o.Offer(source, lines)
	}
	return sink.Append(source, lines)
}

// keyPattern matches a Data Source key as Flowmon makes them: "flm_" and 43 URL-safe base64
// characters. It takes 20 or more, so a key cut short is caught too, and needs the start of
// the text or a character that can't be part of a word before "flm_", so names such as
// "flm_web_1" and "libflm_core.so" are left alone.
var keyPattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])flm_[A-Za-z0-9_-]{20,}`)

// Redacted is what replaces a key found in a line.
const Redacted = "flm_[redacted]"

var redactedTemplate = []byte("${1}" + Redacted)

// RedactingSink wraps next so that no Data Source key reaches the Log Store. Senders log
// the address they upload to (systemd-journal-upload does, with the key in its path), and
// a command line can carry it too, so a key would otherwise sit in the logs it unlocks.
// It rewrites every text of a line: message, columns, and the names and values of fields.
// Wrap the queue once, where it is made, so that every log Data Source gets it. A kind
// that encodes bytes as base64 itself must call RedactBytes first, because the text then
// no longer shows the key.
func RedactingSink(next Sink) Sink { return redactingSink{next} }

type redactingSink struct{ next Sink }

func (s redactingSink) Append(source string, lines []logstore.LogLine) error {
	for i := range lines {
		redactLine(&lines[i])
	}
	return s.next.Append(source, lines)
}

func (s redactingSink) Offer(source string, lines []logstore.LogLine) error {
	for i := range lines {
		redactLine(&lines[i])
	}
	return Offer(s.next, source, lines)
}

func redactLine(l *logstore.LogLine) {
	for _, p := range []*string{&l.Message, &l.Host, &l.App, &l.Unit, &l.Container, &l.Sender} {
		*p = RedactString(*p)
	}
	changed := false
	for k, v := range l.Fields {
		if RedactString(k) != k || RedactString(v) != v {
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	out := make(map[string]string, len(l.Fields))
	for k, v := range l.Fields {
		out[RedactString(k)] = RedactString(v)
	}
	l.Fields = out
}

// RedactString replaces every key in s.
func RedactString(s string) string {
	if !strings.Contains(s, "flm_") {
		return s
	}
	return keyPattern.ReplaceAllString(s, "${1}"+Redacted)
}

// RedactBytes replaces every key in b, which it leaves alone when there is none.
func RedactBytes(b []byte) []byte {
	if !bytes.Contains(b, []byte("flm_")) {
		return b
	}
	return keyPattern.ReplaceAll(b, redactedTemplate)
}

// HostField is the optional setting that names the host of lines that don't name one.
const HostField = "host"

// Receivers are the enabled Sources of one kind. A Source has no work of its own to run:
// it is a key the receiver accepts while the Source is enabled, and a health that the
// receiver reports as lines arrive. A kind embeds *Receivers for Validate, Test and Run.
type Receivers struct {
	// OnStop, when set, is called with a Source's ID after its key stopped working: the
	// Source was disabled, deleted or Flowmon is stopping. A kind uses it to drop what it
	// keeps for the Source.
	OnStop func(sourceID string)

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
	run := &Receiver{ID: src.ID, Host: strings.TrimSpace(src.Settings[HostField]), keySum: sha256.Sum256([]byte(src.Settings[KeyField])), rep: rep}
	r.mu.Lock()
	r.running[src.ID] = run
	r.mu.Unlock()
	<-ctx.Done()
	r.mu.Lock()
	if r.running[src.ID] == run {
		delete(r.running, src.ID)
	}
	r.mu.Unlock()
	if r.OnStop != nil {
		r.OnStop(src.ID)
	}
}

// NewReceiver is the health of a Source that has no key to check, for a kind that decides
// who may send some other way (syslog has an allowlist of addresses).
func NewReceiver(id string, rep datasource.Reporter) *Receiver { return &Receiver{ID: id, rep: rep} }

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
	ID string
	// Host is the host of a line that names none, "" to leave it out.
	Host   string
	keySum [sha256.Size]byte
	rep    datasource.Reporter
}

// Received records n lines. The Data Source framework turns them into the Source's health:
// last line received, lines in the last minute, and recovery from being quiet.
func (r *Receiver) Received(n int) { r.rep.Received(n) }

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
		msg := "Flowmon's log queue is full; retry later"
		if errors.Is(err, logstore.ErrUnavailable) {
			msg = "Flowmon's Log Store is unavailable; keep the logs and retry later"
		}
		return Refusal{http.StatusServiceUnavailable, max(1, int(math.Ceil(full.RetryAfter.Seconds()))), msg, false}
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
