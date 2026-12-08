// Package otlplogs receives logs over OTLP/HTTP as a Data Source kind (ADR 0008): Stalwart
// and any app with an OpenTelemetry exporter post to Flowmon's HTTP port, with a key
// that belongs to one Data Source. The receiver is a boundary: it checks the key, parses
// protobuf or JSON, maps records to Log Lines and hands the batch to the Log Store's queue.
package otlplogs

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
)

// Options configure the kind.
type Options struct {
	// Sink takes the Log Lines, normally the Log Store's queue.
	Sink Sink
	// MaxBody limits a request's bytes on the wire; MaxDecoded once decompressed. 0 uses
	// DefaultMaxBody and DefaultMaxDecoded.
	MaxBody, MaxDecoded int64
	Logger              *slog.Logger
	Now                 func() time.Time
}

// Kind is the OTLP logs Data Source kind. A Source has no work of its own to run: it
// is a key the receiver accepts while the Source is enabled, and a health that the
// receiver reports as lines arrive.
type Kind struct {
	opts Options

	mu      sync.Mutex
	running map[string]*running
}

// New returns the kind.
func New(opts Options) *Kind {
	if opts.MaxBody <= 0 {
		opts.MaxBody = DefaultMaxBody
	}
	if opts.MaxDecoded <= 0 {
		opts.MaxDecoded = DefaultMaxDecoded
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Kind{opts: opts, running: map[string]*running{}}
}

// KeyField is the setting that holds a Source's key.
const KeyField = "key"

// Info describes the kind.
func (k *Kind) Info() datasource.KindInfo {
	return datasource.KindInfo{
		Name:         "otlp",
		Title:        "OTLP logs",
		Category:     datasource.CategoryLogs,
		SuccessLabel: "Last line received",
		ReceivePath:  "/otlp",
		Description: "Receives logs over OTLP/HTTP, from Stalwart or any app with an OpenTelemetry exporter. " +
			"The sender posts to the address below plus /v1/logs, with the key as a Bearer token. " +
			"Log lines are kept for the log retention under Settings › Retention (30 days unless changed), apart from Flows. " +
			"Logs can hold personal data, so only Admins and Operators read them.",
		Fields: []datasource.Field{
			{Key: KeyField, Label: "Key", Type: datasource.FieldSecret, Required: true, Generated: true,
				Help: "Flowmon makes it and shows it once. Rotate it to replace it; senders then need the new one."},
		},
	}
}

// Validate has nothing to add to the fields' own checks.
func (k *Kind) Validate(datasource.Settings) error { return nil }

// Test has nothing to connect to: senders connect to Flowmon.
func (k *Kind) Test(context.Context, datasource.Settings) (string, error) {
	return "Nothing to connect to: the sender connects to Flowmon. Send a line and \"Last line received\" shows it.", nil
}

// Run accepts the Source's key until ctx ends. A disabled or deleted Source isn't run,
// so its key stops working at once.
func (k *Kind) Run(ctx context.Context, src datasource.Source, r datasource.Reporter) {
	run := &running{id: src.ID, keySum: sha256.Sum256([]byte(src.Settings[KeyField])), rep: r}
	if src.Settings[KeyField] == "" {
		r.Failed(fmt.Errorf("the Source has no key"))
		<-ctx.Done()
		return
	}
	k.mu.Lock()
	k.running[src.ID] = run
	k.mu.Unlock()
	<-ctx.Done()
	k.mu.Lock()
	if k.running[src.ID] == run {
		delete(k.running, src.ID)
	}
	k.mu.Unlock()
}

// running is one enabled Source the receiver accepts.
type running struct {
	id     string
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

// received records n lines and reports them: last line received, and how many arrived
// in the last minute.
func (r *running) received(n int, now time.Time) {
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
