package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// LogSearchLimits bound what one log search may cost. A zero field takes its default.
type LogSearchLimits struct {
	// Timeout is how long one query may run; Search, Facets and Session then answer with
	// what they have and say the result was cut short.
	Timeout time.Duration
	// RegexMaxRange is the longest time range a regex searches. A longer range is cut to
	// its newest end, and the response says so.
	RegexMaxRange time.Duration
	// TailPoll is how often Tail looks for new lines.
	TailPoll time.Duration
	// TailMaxAge is how long one tail stream lasts before it ends; the browser reconnects
	// from the last event ID, which checks the caller again from the start.
	TailMaxAge time.Duration
	// TailKeepAlive is how often a tail says where it is, which also keeps a proxy from
	// ending a quiet stream.
	TailKeepAlive time.Duration
}

const (
	defaultLogTimeout    = 10 * time.Second
	defaultRegexRange    = 24 * time.Hour
	defaultTailPoll      = 500 * time.Millisecond
	defaultTailMaxAge    = time.Hour
	defaultTailKeepAlive = 15 * time.Second
	tailPage             = 500
	defaultTailBacklog   = logstore.DefaultLimit
	defaultFacetLimit    = 50
	maxFacetLimit        = 1000
	maxLogParamValues    = 50
	cutShortTimeout      = "timeout"
	cutShortRegexRange   = "regexRange"
	cutShortSessionSize  = "limit"
	// cutShortStore means the Log Store couldn't be read, so System logs shows the ring buffer only.
	cutShortStore = "store"
)

func (l LogSearchLimits) withDefaults() LogSearchLimits {
	if l.Timeout <= 0 {
		l.Timeout = defaultLogTimeout
	}
	if l.RegexMaxRange <= 0 {
		l.RegexMaxRange = defaultRegexRange
	}
	if l.TailPoll <= 0 {
		l.TailPoll = defaultTailPoll
	}
	if l.TailMaxAge <= 0 {
		l.TailMaxAge = defaultTailMaxAge
	}
	if l.TailKeepAlive <= 0 {
		l.TailKeepAlive = defaultTailKeepAlive
	}
	return l
}

type logLineJSON struct {
	Time         time.Time         `json:"time"`
	Received     time.Time         `json:"received"`
	Source       string            `json:"source"`
	Sender       string            `json:"sender"`
	Host         string            `json:"host"`
	App          string            `json:"app"`
	Unit         string            `json:"unit,omitempty"`
	Container    string            `json:"container,omitempty"`
	Severity     logstore.Severity `json:"severity"`
	SeverityName string            `json:"severityName"`
	Message      string            `json:"message"`
	Fields       map[string]string `json:"fields,omitempty"`
	TraceID      string            `json:"traceId,omitempty"`
	SpanID       string            `json:"spanId,omitempty"`
	// Device is the Device the line came from, and IPs the addresses it names; the Logs
	// page sets both (loglinks.go).
	Device *deviceRefJSON `json:"device,omitempty"`
	IPs    []logIPJSON    `json:"ips,omitempty"`
}

func logLinesJSON(ls []logstore.LogLine) []logLineJSON {
	out := make([]logLineJSON, len(ls))
	for i, l := range ls {
		out[i] = logLineJSON{l.Time, l.Received, l.Source, l.Sender, l.Host, l.App, l.Unit, l.Container,
			l.Severity, l.Severity.String(), l.Message, l.Fields, l.TraceID, l.SpanID, nil, nil}
	}
	return out
}

type logSearchJSON struct {
	Lines []logLineJSON `json:"lines"`
	// Next is the cursor for the next page; empty at the end.
	Next string `json:"next"`
	// Scanned is how many lines in the time range were searched through.
	Scanned int64 `json:"scanned"`
	// CutShort says which limit ended the search early: "timeout" or "regexRange".
	CutShort []string `json:"cutShort"`
	// Searched is the time range actually searched, set when a regex cut it down.
	Searched *logRangeJSON `json:"searched,omitempty"`
}

type logRangeJSON struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type facetJSON struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

type logFacetsJSON struct {
	Sources    []facetJSON   `json:"sources"`
	Hosts      []facetJSON   `json:"hosts"`
	Apps       []facetJSON   `json:"apps"`
	Units      []facetJSON   `json:"units"`
	Containers []facetJSON   `json:"containers"`
	CutShort   []string      `json:"cutShort"`
	Searched   *logRangeJSON `json:"searched,omitempty"`
}

type logSessionJSON struct {
	SpanID   string        `json:"spanId"`
	Lines    []logLineJSON `json:"lines"`
	CutShort []string      `json:"cutShort"`
}

// logQuery is a log request after parsing.
type logQuery struct {
	f logstore.Filter
	// cut says which limits the Device filters met: they ride along in cutShort.
	cut    []string
	cursor logstore.Cursor
	// after resumes Tail; backlog is how many past lines Tail starts with.
	after   logstore.Cursor
	backlog int
	// perFacet is the length of each Facets list.
	perFacet int
}

var errBadLogQuery = errors.New("bad log query")

func badQuery(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errBadLogQuery, fmt.Sprintf(format, a...))
}

// parseLogQuery turns query parameters into a Filter and rejects what can't run. Lines
// of the Flowmon Data Source are excluded unless p holds system:logs.
func parseLogQuery(v url.Values, p auth.Principal) (logQuery, error) {
	var q logQuery
	f := &q.f
	for _, t := range []struct {
		name string
		into *time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if s := v.Get(t.name); s != "" {
			var err error
			if *t.into, err = time.Parse(time.RFC3339, s); err != nil {
				return q, badQuery("%s must be an RFC 3339 time", t.name)
			}
		}
	}
	if !f.From.IsZero() && !f.To.IsZero() && !f.To.After(f.From) {
		return q, badQuery("to must be after from")
	}
	for _, m := range []struct {
		name string
		into *[]string
	}{{"source", &f.Sources}, {"host", &f.Hosts}, {"app", &f.Apps}, {"unit", &f.Units}, {"container", &f.Containers}} {
		vals := v[m.name]
		if len(vals) > maxLogParamValues {
			return q, badQuery("at most %d %s values", maxLogParamValues, m.name)
		}
		*m.into = vals
	}
	if s := v.Get("severity"); s != "" {
		sev, err := parseSeverity(s)
		if err != nil {
			return q, err
		}
		f.AtLeast = &sev
	}
	if s := v.Get("atMost"); s != "" {
		sev, err := parseSeverity(s)
		if err != nil {
			return q, err
		}
		f.AtMost = &sev
	}
	f.Text, f.Anywhere, f.Regex = v.Get("q"), v.Get("anywhere"), v.Get("regex")
	if len(v["field"]) > 0 {
		f.Fields = map[string]string{}
	}
	for _, kv := range v["field"] {
		k, val, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return q, badQuery("field must be name=value")
		}
		if prev, dup := f.Fields[k]; dup && prev != val {
			return q, badQuery("field %q has two values", k)
		}
		f.Fields[k] = val
	}
	f.TraceID, f.SpanID = v.Get("trace"), v.Get("span")
	f.Mention = strings.TrimSpace(v.Get("mention"))
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > logstore.MaxLimit {
			return q, badQuery("limit must be between 1 and %d", logstore.MaxLimit)
		}
		f.Limit = n
	}
	q.cursor = logstore.Cursor(v.Get("cursor"))
	q.after = logstore.Cursor(v.Get("after"))
	q.backlog = defaultTailBacklog
	if s := v.Get("backlog"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > logstore.MaxLimit {
			return q, badQuery("backlog must be between 0 and %d", logstore.MaxLimit)
		}
		q.backlog = n
	}
	q.perFacet = defaultFacetLimit
	if s := v.Get("facetLimit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxFacetLimit {
			return q, badQuery("facetLimit must be between 1 and %d", maxFacetLimit)
		}
		q.perFacet = n
	}
	if err := f.Validate(); err != nil {
		return q, badQuery("%s", strings.TrimPrefix(err.Error(), logstore.ErrBadFilter.Error()+": "))
	}
	f.ExcludeSources = v["excludeSource"]
	if len(f.ExcludeSources) > maxLogParamValues {
		return q, badQuery("at most %d excludeSource values", maxLogParamValues)
	}
	if !p.Can(auth.SystemLogs) {
		f.ExcludeSources = append(f.ExcludeSources, logstore.FlowmonSource)
	}
	return q, nil
}

// parseSeverity reads a level by name ("warning") or number ("4").
func parseSeverity(s string) (logstore.Severity, error) {
	for i := logstore.Emergency; i <= logstore.Debug; i++ {
		if strings.EqualFold(s, i.String()) {
			return i, nil
		}
	}
	if n, err := strconv.Atoi(s); err == nil && logstore.Severity(n).Valid() && n >= 0 {
		return logstore.Severity(n), nil
	}
	return 0, badQuery("severity must be one of emergency, alert, critical, error, warning, notice, info, debug, or 0 to 7")
}

// capRegexRange cuts a regex search to its newest RegexMaxRange. It reports the range
// searched when it cut, or nil.
func capRegexRange(f *logstore.Filter, now time.Time, max time.Duration) *logRangeJSON {
	if f.Regex == "" {
		return nil
	}
	to := f.To
	if to.IsZero() {
		to = now
	}
	if !f.From.IsZero() && to.Sub(f.From) <= max {
		return nil
	}
	f.From, f.To = to.Add(-max), to
	return &logRangeJSON{f.From, f.To}
}

func cutShortList(timedOut bool, searched *logRangeJSON) []string {
	out := []string{}
	if searched != nil {
		out = append(out, cutShortRegexRange)
	}
	if timedOut {
		out = append(out, cutShortTimeout)
	}
	return out
}

func facetsJSON(fs []logstore.Facet) []facetJSON {
	out := make([]facetJSON, len(fs))
	for i, f := range fs {
		out[i] = facetJSON{f.Value, f.Count}
	}
	return out
}

func logQueryOf(w http.ResponseWriter, r *http.Request, links *logLinks) (logQuery, bool) {
	p, _ := auth.PrincipalFrom(r.Context())
	q, err := parseLogQuery(r.URL.Query(), p)
	if err == nil {
		err = links.apply(r.Context(), &q, r.URL.Query())
	}
	switch {
	case err == nil:
		return q, true
	case errors.Is(err, errLogForbidden):
		errorJSON(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, errLogLookup):
		errorJSON(w, http.StatusInternalServerError, err.Error())
	default:
		errorJSON(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadLogQuery.Error()+": "))
	}
	return q, false
}

// logEngineError answers an engine error: 400 for input the engine refused, 500 else.
func logEngineError(w http.ResponseWriter, r *http.Request, opts Options, what string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, logstore.ErrBadCursor):
		errorJSON(w, http.StatusBadRequest, "bad cursor")
	case errors.Is(err, logstore.ErrBadFilter):
		errorJSON(w, http.StatusBadRequest, err.Error())
	default:
		return queryError(w, r, opts.Logger, what, err)
	}
	return true
}

// logSource is where the log routes read from: the Log Store, or for System logs the
// ring buffer with the Log Store behind it. One set of handlers serves both.
type logSource interface {
	// search returns a page and the extra cutShort reasons, such as cutShortStore.
	search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (logstore.Page, []string, error)
	tail(ctx context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error)
	facets(ctx context.Context, f logstore.Filter, perFacet int) (logstore.Facets, error)
	session(ctx context.Context, spanID string) ([]logstore.LogLine, error)
}

// storeSource reads the Log Store.
type storeSource struct{ e logstore.Engine }

func (s storeSource) search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (logstore.Page, []string, error) {
	p, err := s.e.Search(ctx, f, page)
	return p, nil, err
}
func (s storeSource) tail(ctx context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error) {
	return s.e.Tail(ctx, f, after)
}
func (s storeSource) facets(ctx context.Context, f logstore.Filter, n int) (logstore.Facets, error) {
	return s.e.Facets(ctx, f, n)
}
func (s storeSource) session(ctx context.Context, span string) ([]logstore.LogLine, error) {
	return s.e.Session(ctx, span)
}

// logRoutes says where one set of log routes lives and what it reads.
type logRoutes struct {
	prefix string
	perm   auth.Permission
	src    logSource
	// links adds Devices and addresses to lines and takes the device and address filters;
	// System logs, whose lines are Flowmon's own, has none.
	links *logLinks
}

func registerLogSearch(rt *router, opts Options) {
	registerLogRoutes(rt, opts, logRoutes{prefix: "/api/logs", perm: auth.LogsRead, src: storeSource{opts.LogStore.Engine}, links: opts.links})
	registerLogPurge(rt, opts)
}

// lineJSON is lines as the routes send them, with Devices and addresses when the routes have links.
func (lr logRoutes) lineJSON(ctx context.Context, ls []logstore.LogLine) []logLineJSON {
	if lr.links == nil {
		return logLinesJSON(ls)
	}
	return lr.links.lines(ctx, ls)
}

func registerLogRoutes(rt *router, opts Options, lr logRoutes) {
	src, p := lr.src, lr.prefix
	lim := opts.LogStore.Search.withDefaults()
	if lr.links != nil {
		registerLogCount(rt, lr, lim, opts)
		registerLogHistogram(rt, lr, lim, opts)
	}

	rt.handle(lr.perm, "GET "+p, func(w http.ResponseWriter, r *http.Request) {
		q, ok := logQueryOf(w, r, lr.links)
		if !ok {
			return
		}
		searched := capRegexRange(&q.f, opts.Now(), lim.RegexMaxRange)
		ctx, cancel := context.WithTimeout(r.Context(), lim.Timeout)
		defer cancel()
		page, extra, err := src.search(ctx, q.f, q.cursor)
		if logEngineError(w, r, opts, "log search", err) {
			return
		}
		writeJSON(w, http.StatusOK, logSearchJSON{Lines: lr.lineJSON(r.Context(), page.Lines), Next: string(page.Next),
			Scanned: page.Scanned, CutShort: append(append(cutShortList(page.Incomplete, searched), extra...), q.cut...), Searched: searched})
	})

	rt.handle(lr.perm, "GET "+p+"/facets", func(w http.ResponseWriter, r *http.Request) {
		q, ok := logQueryOf(w, r, lr.links)
		if !ok {
			return
		}
		searched := capRegexRange(&q.f, opts.Now(), lim.RegexMaxRange)
		ctx, cancel := context.WithTimeout(r.Context(), lim.Timeout)
		defer cancel()
		fs, err := src.facets(ctx, q.f, q.perFacet)
		if logEngineError(w, r, opts, "log facets", err) {
			return
		}
		writeJSON(w, http.StatusOK, logFacetsJSON{Sources: facetsJSON(fs.Sources), Hosts: facetsJSON(fs.Hosts), Apps: facetsJSON(fs.Apps),
			Units: facetsJSON(fs.Units), Containers: facetsJSON(fs.Containers), CutShort: append(cutShortList(fs.Incomplete, searched), q.cut...), Searched: searched})
	})

	rt.handle(lr.perm, "GET "+p+"/session/{spanId}", func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		span := r.PathValue("spanId")
		ctx, cancel := context.WithTimeout(r.Context(), lim.Timeout)
		defer cancel()
		ls, err := src.session(ctx, span)
		out := logSessionJSON{SpanID: span, Lines: []logLineJSON{}, CutShort: []string{}}
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			out.CutShort = append(out.CutShort, cutShortTimeout)
		case logEngineError(w, r, opts, "log session", err):
			return
		default:
			if len(ls) >= logstore.SessionLimit {
				out.CutShort = append(out.CutShort, cutShortSessionSize)
			}
			if !p.Can(auth.SystemLogs) {
				ls = withoutSource(ls, logstore.FlowmonSource)
			}
			out.Lines = lr.lineJSON(r.Context(), ls)
		}
		writeJSON(w, http.StatusOK, out)
	})

	rt.handle(lr.perm, "GET "+p+"/tail", func(w http.ResponseWriter, r *http.Request) {
		q, ok := logQueryOf(w, r, lr.links)
		if !ok {
			return
		}
		// The browser's own reconnect repeats the address, whose after is then the older one.
		if id := r.Header.Get("Last-Event-ID"); id != "" {
			q.after = logstore.Cursor(id)
		}
		tailLogs(w, r, opts, lr, lim, q)
	})
}

// tailReset ends a tail whose cursor the Log Store's engine switch made meaningless. The
// event tells the page to start the tail again from the newest lines.
func tailReset(w http.ResponseWriter, rc *http.ResponseController, started bool) {
	if !started {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
	}
	_, _ = fmt.Fprint(w, "event: reset\ndata: {}\n\n")
	_ = rc.Flush()
}

func withoutSource(ls []logstore.LogLine, source string) []logstore.LogLine {
	out := ls[:0:0]
	for _, l := range ls {
		if l.Source != source {
			out = append(out, l)
		}
	}
	return out
}

// tailLogs streams new lines as Server-Sent Events until the client goes away, Flowmon
// stops, the stream reaches lim.TailMaxAge, or the caller no longer holds the route's permission (checked on
// every tick). Each "lines" event carries a JSON array and the cursor as its id, so a
// reconnecting EventSource sends Last-Event-ID and resumes without a gap or a repeat. A
// "position" event has only the id: at the start and as the keep-alive, because lines that
// match may not come for days.
func tailLogs(w http.ResponseWriter, r *http.Request, opts Options, lr logRoutes, lim LogSearchLimits, q logQuery) {
	src := lr.src
	rc := http.NewResponseController(w)
	// The stream outlives the server's write timeout.
	_ = rc.SetWriteDeadline(time.Time{})
	ctx, done := opts.untilStopping(w, r)
	defer done()
	r = r.WithContext(ctx)

	poll := func(f logstore.Filter, after logstore.Cursor, limit int) (logstore.TailPage, error) {
		qctx, cancel := context.WithTimeout(ctx, lim.Timeout)
		defer cancel()
		f.Limit = limit
		tp, err := src.tail(qctx, f, after)
		if err != nil && errors.Is(qctx.Err(), context.DeadlineExceeded) {
			err = errors.Join(context.DeadlineExceeded, err) // an engine may word it its own way
		}
		return tp, err
	}
	cur := q.after
	var backlog []logstore.LogLine
	if cur == "" {
		// Where new lines start. It is found with a bound in time, so it is quick however many
		// lines are kept and however few of them match.
		newest := q.f
		newest.From, newest.To = opts.Now(), time.Time{}
		tp, err := poll(newest, "", 1)
		if logEngineError(w, r, opts, "log tail", err) {
			return
		}
		cur = tp.Next
		if q.backlog > 0 {
			tp, err := poll(q.f, "", q.backlog)
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				// Few lines match in a large store. The stream starts without the older ones.
				opts.Logger.Debug("log tail starts without older lines: finding them took too long")
			case logEngineError(w, r, opts, "log tail", err):
				return
			default:
				cur, backlog = tp.Next, tp.Lines
			}
		}
	} else if _, err := poll(q.f, cur, 1); errors.Is(err, logstore.ErrStaleCursor) {
		// A reconnecting browser from before the Log Store switched engines: tell it to start over.
		tailReset(w, rc, false)
		return
	} else if !errors.Is(err, context.DeadlineExceeded) && logEngineError(w, r, opts, "log tail", err) {
		// Only a bad cursor or filter is refused here; it's rejected before the stream starts.
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(lines []logstore.LogLine, id logstore.Cursor) bool {
		data, _ := json.Marshal(lr.lineJSON(ctx, lines))
		if _, err := fmt.Fprintf(w, "id: %s\nevent: lines\ndata: %s\n\n", id, data); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if _, err := fmt.Fprint(w, "retry: 2000\n\n"); err != nil || rc.Flush() != nil {
		return
	}
	position := func() bool {
		event := ": keep-alive\n\n" // an empty Log Store has no position
		if cur != "" {
			event = fmt.Sprintf("id: %s\nevent: position\ndata: {}\n\n", cur)
		}
		if _, err := fmt.Fprint(w, event); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if len(backlog) > 0 {
		if !send(backlog, cur) {
			return
		}
	} else if !position() {
		return
	}

	// The query already leaves out Flowmon's own lines for a caller without system:logs, so
	// the stream ends if that changes either way.
	opener, _ := auth.PrincipalFrom(ctx)
	sawSystem := opener.Can(auth.SystemLogs)
	stillAllowed := func() bool {
		if opts.Auth == nil {
			return true
		}
		p, err := authenticateRequest(r, opts)
		return err == nil && refusal(p, true, lr.perm, routeGate{}) == "" && p.Can(auth.SystemLogs) == sawSystem
	}
	expired := time.NewTimer(lim.TailMaxAge)
	defer expired.Stop()
	tick := time.NewTicker(lim.TailPoll)
	defer tick.Stop()
	keepAlive := time.NewTicker(lim.TailKeepAlive)
	defer keepAlive.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-expired.C:
			return
		case <-keepAlive.C:
			if !stillAllowed() || !position() {
				return
			}
		case <-tick.C:
			if !stillAllowed() {
				return
			}
			for {
				tp, err := poll(q.f, cur, tailPage)
				if errors.Is(err, logstore.ErrStaleCursor) {
					tailReset(w, rc, true)
					return
				}
				if err != nil {
					if ctx.Err() == nil {
						opts.Logger.Warn("log tail", "err", err)
					}
					break // a slow or failed poll is retried on the next tick
				}
				cur = tp.Next
				if len(tp.Lines) > 0 && !send(tp.Lines, cur) {
					return
				}
				if len(tp.Lines) < tailPage {
					break
				}
			}
		}
	}
}
