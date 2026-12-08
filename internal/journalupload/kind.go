// Package journalupload receives a systemd journal as a Data Source kind (ADR 0008):
// systemd-journal-upload on a Podman or systemd host posts its entries to Flowmon's
// HTTP port, with the Data Source's key in the address. The receiver is a boundary: it
// checks the key, reads the Journal Export Format as it streams in, drops entries it
// has stored already, maps the rest to Log Lines and hands them to the Log Store's queue.
package journalupload

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// Defaults for Options.
const (
	// DefaultMaxNewBytes is how many bytes of new entries one request may bring. A
	// request can legitimately be a whole backlog (the uploader sends everything it has
	// not sent in one request), so this is high.
	DefaultMaxNewBytes = 1 << 30
	// DefaultBatchLines is how many entries are queued at once.
	DefaultBatchLines = 1000
)

// Options configure the kind.
type Options struct {
	// Sink takes the Log Lines, normally the Log Store's queue.
	Sink logreceive.Sink
	// Recent returns the newest Log Lines a Source has stored, newest first or last. The
	// kind reads their cursors after a restart to know what it has stored already. nil
	// means every start begins with nothing stored.
	Recent func(ctx context.Context, source string) ([]logstore.LogLine, error)
	// MaxNewBytes limits the bytes of new entries in one request; 0 uses DefaultMaxNewBytes.
	// Entries already stored don't count, so a backlog larger than the limit still gets
	// through, one limit's worth per attempt.
	MaxNewBytes int64
	// BatchLines is how many entries are queued at once; 0 uses DefaultBatchLines.
	BatchLines int
	// Limits cut over-long values.
	Limits Limits
	// ReadTimeout is how long the receiver waits for more of a request's body, again after
	// each batch. 0 means 30 seconds.
	ReadTimeout time.Duration
	Logger      *slog.Logger
	Now         func() time.Time
}

// Kind is the Journal Data Source kind. Its Sources are keys the receiver accepts while
// enabled (see logreceive).
type Kind struct {
	*logreceive.Receivers
	opts Options

	mu   sync.Mutex
	seen map[string]*seen
}

// New returns the kind.
func New(opts Options) *Kind {
	if opts.MaxNewBytes <= 0 {
		opts.MaxNewBytes = DefaultMaxNewBytes
	}
	if opts.BatchLines <= 0 {
		opts.BatchLines = DefaultBatchLines
	}
	if opts.ReadTimeout <= 0 {
		opts.ReadTimeout = 30 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Kind{Receivers: logreceive.New(opts.Now), opts: opts, seen: map[string]*seen{}}
}

// KeyField is the setting that holds a Source's key.
const KeyField = logreceive.KeyField

// Info describes the kind.
func (k *Kind) Info() datasource.KindInfo {
	return datasource.KindInfo{
		Name:         "journal",
		Title:        "Journal",
		Category:     datasource.CategoryLogs,
		SuccessLabel: "Last line received",
		ReceivePath:  "/journal",
		KeyInPath:    true,
		Description: "Receives a systemd journal from systemd-journal-upload, for Podman hosts with quadlets and containers, and any systemd server. " +
			"systemd-journal-upload can't send a header, so the key is the last part of the address: put the address below, a slash and the key in its upload.conf. " +
			"It remembers how far it got, and Flowmon drops lines it has stored already, so a restart or an outage loses and doubles nothing. " +
			"Log lines are kept for the log retention under Settings › Retention (30 days unless changed), apart from Flows. " +
			"Logs can hold personal data, so only Admins and Operators read them.",
		Fields: []datasource.Field{
			{Key: KeyField, Label: "Key", Type: datasource.FieldSecret, Required: true, Generated: true,
				Help: "Flowmon makes it and shows it once. Rotate it to replace it; senders then need the new one."},
		},
	}
}

// state is what Source id has stored: read from the Log Store the first time it is needed.
func (k *Kind) state(ctx context.Context, id string) (*seen, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if s, ok := k.seen[id]; ok {
		return s, nil
	}
	s := &seen{far: map[string]cursor{}}
	if k.opts.Recent != nil {
		lines, err := k.opts.Recent(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, l := range lines {
			if c, ok := parseCursor(l.Fields[CursorField]); ok {
				s.record(c)
			}
		}
	}
	k.seen[id] = s
	return s, nil
}
