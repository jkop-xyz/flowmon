package journalupload

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// ContentType is what systemd-journal-upload sends.
const ContentType = "application/vnd.fdo.journal"

// fullStep is the longest pause between tries on a full queue.
const fullStep = 250 * time.Millisecond

// Handler serves POST /journal/<key>/upload. The key is in the path, so nothing here
// writes the request's URL anywhere: not into a log line, not into an error message.
func (k *Kind) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /journal/{key}/upload", k.serveUpload)
	return mux
}

func (k *Kind) serveUpload(w http.ResponseWriter, r *http.Request) {
	src, ok := k.Authenticate(r.PathValue("key"))
	if !ok {
		reply(w, http.StatusUnauthorized, "wrong key: the Data Source's key is the last part of the address, before /upload")
		return
	}
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != ContentType {
		reply(w, http.StatusUnsupportedMediaType, "Content-Type must be "+ContentType)
		return
	}
	if enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc != "" && enc != "identity" {
		reply(w, http.StatusUnsupportedMediaType, "Content-Encoding is not supported: turn compression off in the uploader")
		return
	}
	st, err := k.state(r.Context(), src.ID)
	if err != nil {
		k.opts.Logger.Error("reading what the journal source has stored", "source", src.ID, "err", err)
		w.Header().Set("Retry-After", "5")
		reply(w, http.StatusServiceUnavailable, "Flowmon can't read its log store yet; retry later")
		return
	}
	up := &upload{k: k, ctx: r.Context(), src: src, seen: st, w: w, rc: http.NewResponseController(w), sender: senderAddr(r)}
	up.windowStart = time.Now()
	up.extendDeadlines()
	p := NewParser(&progressBody{up, r.Body}, k.opts.Limits)
	for {
		e, err := p.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			up.fail(err)
			return
		}
		if !up.add(e) {
			return
		}
	}
	if !up.flush() {
		return
	}
	reply(w, http.StatusAccepted, "OK.")
}

// upload is one request being read.
type upload struct {
	k      *Kind
	ctx    context.Context
	src    *logreceive.Receiver
	seen   *seen
	w      http.ResponseWriter
	rc     *http.ResponseController
	sender string

	batch      []queued
	batchBytes int64
	newBytes   int64

	// windowStart and windowBytes measure how fast the body arrives: see progress.
	windowStart time.Time
	windowBytes int64
}

// progressBody tells the upload how many bytes arrived.
type progressBody struct {
	u *upload
	r io.Reader
}

func (p *progressBody) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.u.progress(n)
	}
	return n, err
}

// progress gives the request more time to be read when its bytes arrive at MinRate or
// faster, measured over a third of the timeout. A backlog streams for as long as it takes,
// and the resend after a failure starts with entries Flowmon has already, which a slow
// sender needs as long as new ones. A sender below the rate gets no more time, so it ends
// when the time it had runs out.
func (u *upload) progress(n int) {
	u.windowBytes += int64(n)
	window := u.k.opts.ReadTimeout / 3
	elapsed := time.Since(u.windowStart)
	if elapsed < window {
		u.extendDeadlines()
		return
	}
	if float64(u.windowBytes)/elapsed.Seconds() >= float64(u.k.opts.MinRate) {
		u.windowStart, u.windowBytes = time.Now(), 0
		u.extendDeadlines()
	}
}

type queued struct {
	line   logstore.LogLine
	cursor cursor
	hasCur bool
	size   int64
}

// add takes an entry; it queues a full batch. It returns false once it has answered.
func (u *upload) add(e *Entry) bool {
	line := mapEntry(e, u.sender)
	q := queued{line: line, size: e.Size}
	q.cursor, q.hasCur = parseCursor(line.Fields[CursorField])
	u.batch = append(u.batch, q)
	u.batchBytes += e.Size
	if len(u.batch) < u.k.opts.BatchLines && u.batchBytes < u.k.opts.BatchBytes {
		return true
	}
	return u.flush()
}

// flush drops what is stored already, queues the rest and records how far it got, all
// under the Source's lock so that two requests can't both store the same entry. When the
// queue is full it waits a few seconds for room, and with it the uploader, which can't
// send faster than this reads. It returns false once it has answered.
func (u *upload) flush() bool {
	if len(u.batch) == 0 {
		return true
	}
	batch := u.batch
	u.batch, u.batchBytes = nil, 0

	start := time.Now()
	for {
		last := time.Since(start) >= u.k.opts.FullWait
		n, size, err := u.store(batch, last)
		if err == nil {
			if n > 0 {
				u.src.Received(n)
			}
			u.newBytes += size
			if u.newBytes > u.k.opts.MaxNewBytes {
				reply(u.w, http.StatusRequestEntityTooLarge, "the request brings more new entries than one request may; the uploader sends the rest when it retries")
				return false
			}
			return true
		}
		if u.ctx.Err() != nil {
			return false
		}
		var full *logstore.FullError
		if !errors.As(err, &full) || last {
			u.refuse(err)
			return false
		}
		select {
		case <-u.ctx.Done():
			return false
		case <-time.After(min(full.RetryAfter, fullStep, max(0, u.k.opts.FullWait-time.Since(start)))):
		}
	}
}

// store queues the entries of batch that aren't stored yet, and returns how many it queued
// and the wire bytes of those that have a cursor (the others can't be told from a resend, so
// they don't count towards the request's limit). Unless it is the last try, entries that find
// no room are not counted as refused.
func (u *upload) store(batch []queued, last bool) (int, int64, error) {
	if err := u.seen.lock(u.ctx); err != nil {
		return 0, 0, err
	}
	defer u.seen.unlock()
	var lines []logstore.LogLine
	var size int64
	for _, q := range batch {
		if q.hasCur && !u.seen.isNew(q.cursor) {
			continue
		}
		lines = append(lines, q.line)
		if q.hasCur {
			size += q.size
		}
	}
	if len(lines) == 0 {
		return 0, 0, nil
	}
	queue := u.k.opts.Sink.Append
	if !last {
		queue = func(source string, lines []logstore.LogLine) error {
			return logreceive.Offer(u.k.opts.Sink, source, lines)
		}
	}
	if err := queue(u.src.ID, lines); err != nil {
		return 0, 0, err
	}
	for _, q := range batch {
		if q.hasCur {
			u.seen.record(q.cursor)
		}
	}
	return len(lines), size, nil
}

func (u *upload) extendDeadlines() {
	_ = u.rc.SetReadDeadline(time.Now().Add(u.k.opts.ReadTimeout))
	_ = u.rc.SetWriteDeadline(time.Now().Add(u.k.opts.ReadTimeout + 30*time.Second))
}

func (u *upload) refuse(err error) {
	refusal := logreceive.RefusalFor(err)
	if refusal.Internal {
		u.k.opts.Logger.Error("queuing journal entries", "source", u.src.ID, "err", err)
	}
	refusal.SetRetryAfter(u.w.Header())
	reply(u.w, refusal.Status, refusal.Message)
}

// fail answers a stream that broke. Entries queued before the break stay stored, and the
// uploader's resend is deduplicated.
func (u *upload) fail(err error) {
	if errors.Is(err, ErrMalformed) {
		reply(u.w, http.StatusBadRequest, err.Error())
		return
	}
	// The sender hung up or timed out: nothing to tell it, but note it for the logs.
	u.k.opts.Logger.Warn("journal upload ended early", "source", u.src.ID, "sender", u.sender, "err", err)
	reply(u.w, http.StatusBadRequest, "the request ended before its last entry")
}

func reply(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, strings.TrimSpace(msg)+"\n")
}

// senderAddr is the peer's address without the port. A proxy in front shows as the sender.
func senderAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
