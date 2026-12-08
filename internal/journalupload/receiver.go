package journalupload

import (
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
	st, err := k.state(r.Context(), src.ID)
	if err != nil {
		k.opts.Logger.Error("reading what the journal source has stored", "source", src.ID, "err", err)
		w.Header().Set("Retry-After", "5")
		reply(w, http.StatusServiceUnavailable, "Flowmon can't read its log store yet; retry later")
		return
	}
	up := &upload{k: k, src: src, seen: st, w: w, rc: http.NewResponseController(w), sender: senderAddr(r)}
	p := NewParser(r.Body, k.opts.Limits)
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
	src    *logreceive.Receiver
	seen   *seen
	w      http.ResponseWriter
	rc     *http.ResponseController
	sender string

	batch    []queued
	newBytes int64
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
	if len(u.batch) < u.k.opts.BatchLines {
		return true
	}
	return u.flush()
}

// flush drops what is stored already, queues the rest and records how far it got, all
// under the Source's lock so that two requests can't both store the same entry. It
// returns false once it has answered.
func (u *upload) flush() bool {
	if len(u.batch) == 0 {
		return true
	}
	batch := u.batch
	u.batch = nil

	u.seen.mu.Lock()
	var lines []logstore.LogLine
	var size int64
	for _, q := range batch {
		if q.hasCur && !u.seen.isNew(q.cursor) {
			continue
		}
		lines = append(lines, q.line)
		size += q.size
	}
	if len(lines) > 0 {
		if err := u.k.opts.Sink.Append(u.src.ID, lines); err != nil {
			u.seen.mu.Unlock()
			u.refuse(err)
			return false
		}
		for _, q := range batch {
			if q.hasCur {
				u.seen.record(q.cursor)
			}
		}
	}
	u.seen.mu.Unlock()

	if len(lines) > 0 {
		u.src.Received(len(lines), u.k.opts.Now())
	}
	u.newBytes += size
	if u.newBytes > u.k.opts.MaxNewBytes {
		reply(u.w, http.StatusRequestEntityTooLarge, "the request brings more new entries than one request may; the uploader sends the rest when it retries")
		return false
	}
	// A backlog streams for as long as it takes; each batch that arrives earns more time.
	_ = u.rc.SetReadDeadline(u.k.opts.Now().Add(u.k.opts.ReadTimeout))
	_ = u.rc.SetWriteDeadline(u.k.opts.Now().Add(u.k.opts.ReadTimeout + 30*time.Second))
	return true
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
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, ErrMalformed):
		reply(u.w, http.StatusBadRequest, err.Error())
	case errors.As(err, &tooBig):
		reply(u.w, http.StatusRequestEntityTooLarge, "the request is too large")
	default:
		// The sender hung up or timed out: nothing to tell it, but note it for the logs.
		u.k.opts.Logger.Warn("journal upload ended early", "source", u.src.ID, "sender", u.sender, "err", err)
		reply(u.w, http.StatusBadRequest, "the request ended before its last entry")
	}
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
