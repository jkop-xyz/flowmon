package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
)

// auditLog writes the audit log. Every route registered through the router is audited
// by the router itself, so a new write route needs no extra code; handlers that know
// more than the route does add a target and a summary with auditNote.
type auditLog struct {
	opts Options
	// failures counts entries that could not be written, for /metrics.
	failures atomic.Int64
}

// Field limits keep one request from filling the table.
const (
	maxAuditSummary = 500
	maxAuditName    = 128
)

// record writes one entry for request r. A failure is logged and counted, never
// returned: the change it describes has already happened.
func (a *auditLog) record(r *http.Request, e appstore.AuditEntry) {
	if a == nil || a.opts.AppStore == nil {
		return
	}
	if p, ok := auth.PrincipalFrom(r.Context()); ok && e.Username == "" && e.UserID == "" {
		e.UserID, e.Username = p.UserID, p.Username
		if p.Token != nil {
			e.TokenID, e.TokenName = p.Token.ID, p.Token.Name
		}
	}
	e.At = a.opts.Now()
	e.ClientIP = a.clientIP(r)
	e.Username = clip(e.Username, maxAuditName)
	e.TokenName = clip(e.TokenName, maxAuditName)
	e.Target = clip(e.Target, maxAuditName)
	e.Summary = clip(e.Summary, maxAuditSummary)
	st := a.opts.AppStore.Get()
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err := st.AppendAudit(ctx, e); err != nil {
		a.failures.Add(1)
		a.opts.Logger.Error("writing the audit log", "action", e.Action, "err", err)
	}
}

func (a *auditLog) clientIP(r *http.Request) string {
	if a.opts.Auth != nil {
		return a.opts.Auth.Proxies().ClientIP(r).String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// auditNote is what a handler says about its request. The router fills in whatever the
// handler leaves out.
type auditNote struct {
	kind, target, summary string
	set                   bool
}

type auditNoteKey struct{}

// auditSet describes the change r is making: what it was done to and, in words, what
// changed. The summary must never contain a secret value.
func auditSet(r *http.Request, kind, target, summary string) {
	if n, ok := r.Context().Value(auditNoteKey{}).(*auditNote); ok {
		*n = auditNote{kind: kind, target: target, summary: summary, set: true}
	}
}

// statusRecorder remembers the status a handler wrote.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// routeAudit is what the route registry says about a route.
type routeAudit struct {
	action string
	// kind is the resource the route is about; param names the path value that
	// identifies the one it changes, or "".
	kind, param string
}

// verbs the last path segment of a route can be, when it follows no path value.
var bareVerbs = []string{"refresh", "test", "link", "setup", "enable", "disable", "recovery-codes"}

// auditRoute reads the audit action and target kind out of a route pattern: the
// permission and a short verb ("exporters:write approve"), and the resource.
func auditRoute(perm auth.Permission, pattern string) routeAudit {
	method, path, _ := strings.Cut(pattern, " ")
	segs := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api"), "/"), "/")
	var literals []string
	param := ""
	var extra string
	for i, s := range segs {
		if strings.HasPrefix(s, "{") {
			if param == "" {
				param = strings.Trim(s, "{}")
			}
			continue
		}
		literals = append(literals, s)
		if i == len(segs)-1 && ((i > 0 && strings.HasPrefix(segs[i-1], "{")) || slices.Contains(bareVerbs, s)) {
			extra = s
		}
	}
	verb := map[string]string{"POST": "create", "PUT": "update", "DELETE": "delete"}[method]
	if extra != "" {
		literals = literals[:len(literals)-1]
		if method == "POST" {
			verb = extra
		} else {
			verb += " " + extra
		}
	}
	kind := strings.Join(literals, "/")
	if param != "" {
		// Only what comes before the first path value names the resource.
		kind = ""
		for _, s := range segs {
			if strings.HasPrefix(s, "{") {
				break
			}
			kind += "/" + s
		}
		kind = strings.TrimPrefix(kind, "/")
	}
	return routeAudit{action: string(perm) + " " + verb, kind: kind, param: param}
}

var fieldName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,40}$`)

// bodyFields names the top-level fields of a JSON request body, never their values.
func bodyFields(r *http.Request) string {
	if r.Body == nil || r.ContentLength <= 0 || r.ContentLength > maxBody {
		return ""
	}
	b, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(b))
	if err != nil {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	var names []string
	for k := range m {
		if fieldName.MatchString(k) {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	if len(names) > 10 {
		names = names[:10]
	}
	if len(names) == 0 {
		return ""
	}
	return "fields: " + strings.Join(names, ", ")
}

// audited wraps a write route's handler so a successful request leaves an entry.
func (a *auditLog) audited(perm auth.Permission, pattern string, next http.Handler) http.Handler {
	method, _, found := strings.Cut(pattern, " ")
	if !found || method == "GET" || method == "HEAD" {
		return next
	}
	route := auditRoute(perm, pattern)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := bodyFields(r)
		note := &auditNote{}
		r = r.WithContext(context.WithValue(r.Context(), auditNoteKey{}, note))
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status != 0 && (rec.status < 200 || rec.status > 299) {
			return
		}
		e := appstore.AuditEntry{Action: route.action, TargetKind: route.kind, Summary: fields}
		if route.param != "" {
			e.Target = r.PathValue(route.param)
		}
		if note.set {
			e.TargetKind, e.Target, e.Summary = note.kind, note.target, note.summary
		}
		a.record(r, e)
	})
}
