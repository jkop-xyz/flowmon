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
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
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
	// Personal marks a Channel a user set up for themselves, to an address of their
	// choosing, whose errors are shown to them. They say only that delivery failed: the
	// far end's status and answer, or why a connection failed, would tell the user about
	// places they can't reach themselves.
	Personal bool
}

// ClientTimeout is how long a send may take.
const ClientTimeout = 10 * time.Second

// NewClient returns the HTTP client shared Channels use. An admin sets those up, and may
// point them at services on the local network. It follows a redirect only when the message
// goes with it.
func NewClient() *http.Client {
	return &http.Client{Timeout: ClientTimeout, CheckRedirect: keepMessage}
}

// maxRedirects is how many redirects net/http follows by default.
const maxRedirects = 10

// keepMessage refuses a redirect that would send the request on as a GET without its body,
// which is what net/http makes of a POST after a 301, 302 or 303. The page at the other end
// may well answer 200, so the message would count as sent. A 307 or 308 keeps the POST.
func keepMessage(req *http.Request, via []*http.Request) error {
	if last := via[len(via)-1]; req.Method != last.Method {
		return &droppedByRedirect{status: req.Response.StatusCode,
			toHTTPS: last.URL.Scheme == "http" && req.URL.Scheme == "https" && last.URL.Hostname() == req.URL.Hostname()}
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return nil
}

// droppedByRedirect is a redirect that would have lost the message. It names no address:
// either may hold a token.
type droppedByRedirect struct {
	status int
	// toHTTPS says the redirect goes to the same host over https.
	toHTTPS bool
}

func (e *droppedByRedirect) Error() string {
	fix := "Enter the address it redirects to, usually the one that starts with https://."
	if e.toHTTPS {
		fix = "Enter the address that starts with https:// instead of http://."
	}
	return fmt.Sprintf("the address answers with a redirect (%d %s), which would lose the message. %s", e.status, http.StatusText(e.status), fix)
}

// newPersonalClient returns the HTTP client personal Channels use. It connects only to
// public addresses, checked on the address it dials after DNS has answered, so no name
// can point it inward. It uses no proxy, which would hide where it connects, and follows
// no redirect, which would send a request somewhere else.
func newPersonalClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = (&net.Dialer{Timeout: ClientTimeout, Control: refuseInternal}).DialContext
	return &http.Client{Timeout: ClientTimeout, Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

var errInternalAddress = errors.New("the address is not a public one")

func refuseInternal(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || internal(ap.Addr()) {
		return errInternalAddress
	}
	return nil
}

var (
	// nonPublic are the ranges netip has no method for: "this network", shared address
	// space (carrier-grade NAT), IETF protocol assignments, benchmarking and reserved,
	// broadcast included; and IPv6 site-local, and the ranges that hide an IPv4 address
	// where it can't be read back for sure: Teredo, local-use NAT64, whose prefix may be
	// anything from /48 to /96, and IPv4-translated (SIIT).
	nonPublic = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("fec0::/10"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("64:ff9b:1::/48"),
		netip.MustParsePrefix("::ffff:0:0:0/96")}
	// embedsIPv4 are the IPv6 ranges that hold an IPv4 address, with the byte it starts
	// at: IPv4-compatible, well-known NAT64 and 6to4.
	embedsIPv4 = []struct {
		prefix netip.Prefix
		at     int
	}{
		{netip.MustParsePrefix("::/96"), 12},
		{netip.MustParsePrefix("64:ff9b::/96"), 12},
		{netip.MustParsePrefix("2002::/16"), 2},
	}
)

// internal says whether a is on Flowmon's own host or network rather than the internet:
// loopback, private (unique local in IPv6), link-local, multicast, unspecified, shared
// or reserved, also as an IPv4 address written in IPv6.
func internal(a netip.Addr) bool {
	a = a.WithZone("").Unmap()
	for _, e := range embedsIPv4 {
		if e.prefix.Contains(a) {
			b := a.As16()
			a = netip.AddrFrom4([4]byte(b[e.at : e.at+4]))
			break
		}
	}
	return !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() ||
		slices.ContainsFunc(nonPublic, func(p netip.Prefix) bool { return p.Contains(a) })
}

// deliveryFailed is a personal Channel's error, as its owner sees it.
type deliveryFailed struct {
	what string
	err  error
}

func (e *deliveryFailed) Error() string {
	// A personal Channel reaches only public addresses, so a status is the internet's.
	if re, ok := errors.AsType[*replyError](e.err); ok {
		said := fmt.Sprintf("%s: %d %s", e.what, re.status, http.StatusText(re.status))
		if re.status/100 == 3 {
			said += ". A personal Channel follows no redirect: enter the address it redirects to, usually the one that starts with https://."
		}
		return said
	}
	return e.what + ": the message couldn't be delivered. Check the address and the login; a personal Channel can only reach addresses on the internet."
}

func (e *deliveryFailed) Unwrap() error { return e.err }

// DiagnosisCode keeps a diagnosis to what Error says: a refused login is the internet's
// answer, and anything else, such as a refused connection or a timeout, stays unsaid.
func (e *deliveryFailed) DiagnosisCode() diagnosis.Code {
	if re, ok := errors.AsType[*replyError](e.err); ok && (re.status == http.StatusUnauthorized || re.status == http.StatusForbidden) {
		return diagnosis.CredentialsRejected
	}
	return diagnosis.Unknown
}

// hide replaces a personal Channel's error with one that says only that delivery failed.
func (e Env) hide(what string, err error) error {
	if err == nil || !e.Personal {
		return err
	}
	return &deliveryFailed{what: what, err: err}
}

// reply is the far end's answer to a request.
type reply struct {
	status int
	header http.Header
	// body is the first kilobyte of an error answer; empty for a 2xx.
	body []byte
}

func (r reply) ok() bool { return r.status/100 == 2 }

// replyError is a reply that isn't 2xx, such as `ntfy: 401 Unauthorized: {"code":40101}`.
type replyError struct {
	what   string
	status int
	body   []byte
}

func (e *replyError) Error() string {
	return fmt.Sprintf("%s: %d %s%s", e.what, e.status, http.StatusText(e.status), trimmedBody(e.body))
}

// HTTPStatus is the far end's status, which tells a refused token from other failures.
func (e *replyError) HTTPStatus() int { return e.status }

func replyErr(r reply, what string) error {
	return &replyError{what: what, status: r.status, body: r.body}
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
	if err == nil && !r.ok() {
		err = replyErr(r, what)
	}
	return e.hide(what, err)
}

// maxRetryWait caps how long a rate limited send waits before its one retry.
var maxRetryWait = 30 * time.Second

// doRetrying is do, but when the far end answers 429 with a wait (as retryAfter reads it
// from the answer) it waits that long, capped at maxRetryWait and cut short by ctx, and
// sends once more. req needs a GetBody, which http.NewRequest sets for a bytes.Reader.
func (e Env) doRetrying(ctx context.Context, req *http.Request, what string, retryAfter func(reply) time.Duration) error {
	return e.hide(what, e.retrying(ctx, req, what, retryAfter))
}

func (e Env) retrying(ctx context.Context, req *http.Request, what string, retryAfter func(reply) time.Duration) error {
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
		return replyErr(r, what)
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
		return replyErr(r, what)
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
	return &redacted{msg: msg, err: err}
}

// redacted is an error with secrets cut from its text. It keeps the error it was made
// from, so a diagnosis can still read the error's kind; only the text is ever shown.
type redacted struct {
	msg string
	err error
}

func (r *redacted) Error() string { return r.msg }
func (r *redacted) Unwrap() error { return r.err }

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
