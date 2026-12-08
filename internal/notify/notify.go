// Package notify sends messages to Notification Channels: the destinations a Flowmon
// install is told about, such as an ntfy topic or a webhook. Each Channel kind lives in
// its own file and is listed once in the registry (kinds.go); the Manager (manager.go)
// stores configured Channels in the Flow Store, so sending works when the App Store is
// down (ADR 0001).
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Priority says how urgent a message is. The zero value is Normal.
type Priority int

// The priorities, in order.
const (
	Low Priority = iota - 1
	Normal
	High
	Urgent
)

// String is the priority's name, as the webhook body carries it.
func (p Priority) String() string {
	switch p {
	case Low:
		return "low"
	case High:
		return "high"
	case Urgent:
		return "urgent"
	default:
		return "normal"
	}
}

// Message is what a Channel sends.
type Message struct {
	Title string
	// Body is Markdown.
	Body     string
	Priority Priority
	// Link is an absolute URL to the Flowmon page the message is about; empty when the
	// Public URL isn't set.
	Link string
	Tags []string
	// Event is the structured payload for the webhook; nil for a test.
	Event json.RawMessage
	// To replaces the addresses an email Channel sends to, for a message meant for one
	// user. Other kinds ignore it.
	To []string
	// Thread is a key that groups messages about the same Rule and subject; empty for a
	// test. Email uses it to keep them in one conversation.
	Thread string
	// Images are pictures the body names as ![alt](cid:name). Only email shows them; the
	// other kinds leave them out.
	Images []Image
}

// Image is a PNG sent inside a message.
type Image struct {
	// CID is the name the body refers to it by: lowercase letters, digits and dashes.
	CID string
	PNG []byte
}

// Channel sends messages to one configured destination.
type Channel interface {
	Send(ctx context.Context, m Message) error
}

// Env is what every Channel shares.
type Env struct {
	// Client has a 10 second timeout.
	Client *http.Client
	// UserAgent is "flowmon/<version>".
	UserAgent string
	// PublicURL is where Flowmon is reached; empty when unset.
	PublicURL string
	// HideReplyBody leaves the far end's answer out of errors, keeping only its status.
	// A personal Channel is set up by any user, to an address of their choosing, and
	// its errors are shown to them: with the body, Flowmon would read them pages from
	// the network they can't reach themselves.
	HideReplyBody bool
}

// ClientTimeout is how long a send may take.
const ClientTimeout = 10 * time.Second

// NewClient returns the HTTP client Channels share.
func NewClient() *http.Client { return &http.Client{Timeout: ClientTimeout} }

// reply is the far end's answer to a request.
type reply struct {
	status int
	header http.Header
	// body is the first kilobyte of an error answer; empty for a 2xx.
	body []byte
}

func (r reply) ok() bool { return r.status/100 == 2 }

// replyErr is the error for a reply that isn't 2xx, such as
// `ntfy: 401 Unauthorized: {"code":40101}`, without the body when e.HideReplyBody.
func (e Env) replyErr(r reply, what string) error {
	body := trimmedBody(r.body)
	if e.HideReplyBody {
		body = ""
	}
	return fmt.Errorf("%s: %d %s%s", what, r.status, http.StatusText(r.status), body)
}

// exchange sends req and reads the answer.
func (e Env) exchange(req *http.Request, what string) (reply, error) {
	req.Header.Set("User-Agent", e.UserAgent)
	resp, err := e.Client.Do(req)
	if err != nil {
		// A transport error repeats the URL, which can hold a token.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return reply{}, fmt.Errorf("%s: %w", what, err)
	}
	defer resp.Body.Close()
	r := reply{status: resp.StatusCode, header: resp.Header}
	if r.ok() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return r, nil
	}
	r.body, _ = io.ReadAll(io.LimitReader(resp.Body, 1024))
	return r, nil
}

// do sends req and returns an error carrying the far end's answer when it isn't 2xx.
// what names the kind.
func (e Env) do(req *http.Request, what string) error {
	r, err := e.exchange(req, what)
	if err != nil {
		return err
	}
	if !r.ok() {
		return e.replyErr(r, what)
	}
	return nil
}

// maxRetryWait caps how long a rate limited send waits before its one retry.
var maxRetryWait = 30 * time.Second

// doRetrying is do, but when the far end answers 429 with a wait (as retryAfter reads it
// from the answer) it waits that long, capped at maxRetryWait and cut short by ctx, and
// sends once more. req needs a GetBody, which http.NewRequest sets for a bytes.Reader.
func (e Env) doRetrying(ctx context.Context, req *http.Request, what string, retryAfter func(reply) time.Duration) error {
	again := req.Clone(ctx)
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return err
		}
		again.Body = body
	}
	r, err := e.exchange(req, what)
	if err != nil {
		return err
	}
	if r.ok() {
		return nil
	}
	wait := time.Duration(0)
	if r.status == http.StatusTooManyRequests {
		wait = min(retryAfter(r), maxRetryWait)
	}
	if wait <= 0 {
		return e.replyErr(r, what)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("%s: rate limited, and %w while waiting to retry", what, ctx.Err())
	case <-t.C:
	}
	r, err = e.exchange(again, what)
	if err != nil {
		return err
	}
	if !r.ok() {
		return e.replyErr(r, what)
	}
	return nil
}

// redact removes secrets from err's text, for kinds that put one in a URL or may have it
// echoed back.
func redact(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "…")
		}
	}
	return errors.New(msg)
}

const maxErrorBody = 200

// trimmedBody is ": <body>" with whitespace collapsed and a long body cut; empty for an
// empty body.
func trimmedBody(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if s == "" {
		return ""
	}
	if utf8.RuneCountInString(s) > maxErrorBody {
		s = string([]rune(s)[:maxErrorBody]) + "…"
	}
	return ": " + s
}
