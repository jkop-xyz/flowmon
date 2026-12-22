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
	// DefaultBatchBytes is the most wire bytes of entries queued at once.
	DefaultBatchBytes = 8 << 20
	// DefaultMinRate is the slowest a request may arrive, in bytes a second, and still earn
	// more time to be read. 64 KiB/s is about half a megabit, which a slow uplink or VPN
	// still reaches.
	DefaultMinRate = 64 << 10
	// DefaultFullWait is how long a full queue is waited for before answering 503.
	DefaultFullWait = 5 * time.Second
	// rebuildLines is how many of a host's newest lines the dedup state is rebuilt from.
	rebuildLines = logstore.MaxLimit
	// rebuildHosts is the most hosts of one Source the state is rebuilt for, busiest first.
	// A Source with more hosts than this has the quietest ones' journals forgotten at a
	// restart.
	rebuildHosts = 10_000
)

// Reader is what the kind reads back from the Log Store to know what a Source has
// stored. logstore.Engine implements it.
type Reader interface {
	Tail(ctx context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error)
	Facets(ctx context.Context, f logstore.Filter, perFacet int) (logstore.Facets, error)
}

// Options configure the kind.
type Options struct {
	// Sink takes the Log Lines, normally the Log Store's queue.
	Sink logreceive.Sink
	// Store is read when a Source first gets a request after Flowmon started (or the Source
	// was enabled): the cursors of the newest lines of each of its hosts say what is
	// stored already. nil means every start begins with nothing stored.
	Store Reader
	// MaxNewBytes limits the bytes of new entries in one request; 0 uses DefaultMaxNewBytes.
	// Entries already stored don't count, so a backlog larger than the limit still gets
	// through, one limit's worth per attempt.
	MaxNewBytes int64
	// BatchLines and BatchBytes bound how many entries, and how many wire bytes of them,
	// are held and queued at once; 0 uses DefaultBatchLines and DefaultBatchBytes.
	BatchLines int
	BatchBytes int64
	// FullWait is how long a full queue is waited for, reading slowing meanwhile, before
	// the request is answered 503; 0 uses DefaultFullWait and a negative value doesn't wait.
	FullWait time.Duration
	// Limits cut over-long values.
	Limits Limits
	// ReadTimeout is how long the receiver waits for more of a request's body. Every read
	// that brings bytes starts it again, as long as the request arrives at MinRate or
	// faster, so a slow resend of what is stored already still gets across but a trickle
	// doesn't hold a connection. 0 means 30 seconds.
	ReadTimeout time.Duration
	// MinRate is the slowest, in bytes a second, over a third of ReadTimeout, that still
	// earns more time; 0 uses DefaultMinRate.
	MinRate int64
	Logger  *slog.Logger
	Now     func() time.Time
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
	if opts.BatchBytes <= 0 {
		opts.BatchBytes = DefaultBatchBytes
	}
	if opts.FullWait == 0 {
		opts.FullWait = DefaultFullWait
	}
	if opts.MinRate <= 0 {
		opts.MinRate = DefaultMinRate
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
	k := &Kind{Receivers: logreceive.New(opts.Now), opts: opts, seen: map[string]*seen{}}
	k.OnStop = k.forget
	return k
}

// forget drops what is known of a Source that stopped, so a deleted Source leaves nothing
// behind and a re-enabled one is read from the Log Store again.
func (k *Kind) forget(id string) {
	k.mu.Lock()
	delete(k.seen, id)
	k.mu.Unlock()
}

// KeyField is the setting that holds a Source's key.
const KeyField = logreceive.KeyField

// Info describes the kind.
func (k *Kind) Info() datasource.KindInfo {
	return datasource.KindInfo{
		Name:         "journal",
		Title:        "Journal",
		Category:     datasource.CategoryLogs,
		Push:         true,
		SuccessLabel: "Last line received",
		ReceivePath:  "/journal",
		KeyInPath:    true,
		Description: "Receives a systemd journal from systemd-journal-upload, for Podman hosts with quadlets and containers, and any systemd server. " +
			"systemd-journal-upload can't send a header, so the key is the last part of the address: put the address below, a slash and the key in its upload.conf. " +
			"It remembers how far it got, and Flowmon drops lines it has stored already, so a restart or an outage doubles nothing. " +
			"It loses nothing either, except lines that still wait in Flowmon's memory when Flowmon stops while the Log Store is down. " +
			"Log lines are kept for the log retention under Settings › Retention (30 days unless changed), apart from Flows. " +
			"Logs can hold personal data, so only Admins and Operators read them.",
		Fields: []datasource.Field{
			{Key: KeyField, Label: "Key", Type: datasource.FieldSecret, Required: true, Generated: true,
				Help: "Flowmon makes it and shows it once. Rotate it to replace it; senders then need the new one."},
		},
	}
}

// state is what Source id has stored, read from the Log Store the first time it is needed.
// Only the Source's own lock is held while it is read, and a request that waits for it
// gives up when it is cancelled.
func (k *Kind) state(ctx context.Context, id string) (*seen, error) {
	k.mu.Lock()
	s := k.seen[id]
	if s == nil {
		s = newSeen()
		k.seen[id] = s
	}
	k.mu.Unlock()
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	if s.loaded {
		return s, nil
	}
	far := map[string]cursor{}
	if err := k.rebuild(ctx, id, far); err != nil {
		return nil, err
	}
	s.far, s.loaded = far, true
	return s, nil
}

// rebuild reads the cursors of the newest lines of the Source, and of each of its hosts,
// so that a journal that has been quiet while another sent a lot is still known. A
// host has a journal (a seqnum ID) of its own.
func (k *Kind) rebuild(ctx context.Context, id string, far map[string]cursor) error {
	if k.opts.Store == nil {
		return nil
	}
	take := func(f logstore.Filter) error {
		f.Limit = rebuildLines
		page, err := k.opts.Store.Tail(ctx, f, "")
		if err != nil {
			return err
		}
		for _, l := range page.Lines {
			c, ok := parseCursor(l.Fields[CursorField])
			if !ok {
				continue
			}
			f, have := far[c.seqnumID]
			if !have || c.seqnum > f.seqnum {
				far[c.seqnumID] = cursor{c.seqnumID, c.seqnum, max(c.realtime, f.realtime), c.hash}
			} else {
				f.realtime = max(f.realtime, c.realtime)
				far[c.seqnumID] = f
			}
		}
		return nil
	}
	if err := take(logstore.Filter{Sources: []string{id}}); err != nil {
		return err
	}
	facets, err := k.opts.Store.Facets(ctx, logstore.Filter{Sources: []string{id}}, rebuildHosts)
	if err != nil {
		return err
	}
	for _, h := range facets.Hosts {
		if err := take(logstore.Filter{Sources: []string{id}, Hosts: []string{h.Value}}); err != nil {
			return err
		}
	}
	return nil
}
