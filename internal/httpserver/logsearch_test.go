package httpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
)

// logServer is a users server with a Log Store holding a few lines, and a signed-in
// Operator and Viewer next to the Admin.
type logServer struct {
	*usersServer
	eng      logstore.Engine
	operator *client
	viewer   *client
	// now is the server's clock; lines are relative to it.
	now time.Time
}

func newLogServer(t *testing.T, limits LogSearchLimits, more ...func(*Options)) *logServer {
	t.Helper()
	eng, err := logduckdb.Open(context.Background(), filepath.Join(t.TempDir(), "logs.duckdb"), logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	s := newUsersServer(t, func(o *Options) {
		o.LogStore = &LogStoreOptions{Engine: eng, Search: limits}
		for _, f := range more {
			f(o)
		}
	})
	ls := &logServer{usersServer: s, eng: eng, now: s.now.UTC()}
	ls.operator, _ = s.signedIn("op", "operator")
	ls.viewer, _ = s.signedIn("vw", "viewer")
	return ls
}

func (s *logServer) append(lines ...logstore.LogLine) {
	s.t.Helper()
	if err := s.eng.Append(context.Background(), lines); err != nil {
		s.t.Fatal(err)
	}
}

func (s *logServer) seed() {
	at := func(d time.Duration) time.Time { return s.now.Add(d) }
	s.append(
		logstore.LogLine{Time: at(-30 * time.Hour), Source: "ds-journal", Host: "pod1", App: "caddy", Unit: "caddy.service", Container: "caddy", Severity: logstore.Warning, Message: "TLS handshake timeout from 198.51.100.7"},
		logstore.LogLine{Time: at(-3 * time.Hour), Source: "ds-otlp", Host: "mail", App: "stalwart", Severity: logstore.Info, Message: "smtp session start", Fields: map[string]string{"remoteIp": "192.0.2.7"}, SpanID: "span1"},
		logstore.LogLine{Time: at(-2 * time.Hour), Source: "ds-otlp", Host: "mail", App: "stalwart", Severity: logstore.Error, Message: "smtp session failed", Fields: map[string]string{"remoteIp": "192.0.2.8"}, SpanID: "span2"},
		logstore.LogLine{Time: at(-time.Hour), Source: "ds-otlp", Host: "mail", App: "stalwart", Severity: logstore.Info, Message: "smtp session end", Fields: map[string]string{"remoteIp": "192.0.2.7"}, SpanID: "span1"},
		logstore.LogLine{Time: at(-time.Minute), Source: logstore.FlowmonSource, Host: "flowmon", App: "flowmon", Severity: logstore.Info, Message: "collector started"},
	)
}

func (s *logServer) search(c *client, query string) (int, logSearchJSON) {
	s.t.Helper()
	w := c.do("GET", "/api/logs?"+query, "")
	var out logSearchJSON
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			s.t.Fatalf("%s: %v", w.Body.String(), err)
		}
	}
	return w.Code, out
}

func messages(ls []logLineJSON) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Message
	}
	return out
}

func TestLogSearchNeedsLogsRead(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	for _, path := range []string{"/api/logs", "/api/logs/facets", "/api/logs/session/span1", "/api/logs/tail"} {
		if code := s.viewer.do("GET", path, "").Code; code != http.StatusForbidden {
			t.Errorf("viewer %s: %d", path, code)
		}
		if code := (&client{t: t, h: s.h}).do("GET", path, "").Code; code != http.StatusUnauthorized {
			t.Errorf("signed out %s: %d", path, code)
		}
	}
	if code, _ := s.search(s.operator, ""); code != http.StatusOK {
		t.Errorf("operator: %d", code)
	}
	// A token sees only what it was given.
	secret, _ := issue(t, s.admin, "read only", "30d", "read")
	if code := s.withToken(secret, "GET", "/api/logs", ""); code != http.StatusForbidden {
		t.Errorf("token without logs:read: %d", code)
	}
}

func TestLogSearchFilters(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	from := s.now.Add(-4 * time.Hour).Format(time.RFC3339)
	for name, tc := range map[string]struct {
		query string
		want  []string
	}{
		"all but Flowmon":   {"", []string{"smtp session end", "smtp session failed", "smtp session start", "TLS handshake timeout from 198.51.100.7"}},
		"text":              {"q=SESSION+F", []string{"smtp session failed"}},
		"regex":             {"regex=session+(start|end)%24", []string{"smtp session end", "smtp session start"}},
		"field":             {"field=remoteIp%3D192.0.2.7", []string{"smtp session end", "smtp session start"}},
		"two fields":        {"field=remoteIp%3D192.0.2.7&field=nope%3Dx", nil},
		"severity by name":  {"severity=warning", []string{"smtp session failed", "TLS handshake timeout from 198.51.100.7"}},
		"severity by digit": {"severity=3", []string{"smtp session failed"}},
		"host and app":      {"host=pod1&app=caddy", []string{"TLS handshake timeout from 198.51.100.7"}},
		"two sources":       {"source=ds-otlp&source=ds-journal&from=" + url.QueryEscape(from), []string{"smtp session end", "smtp session failed", "smtp session start"}},
		"unit":              {"unit=caddy.service", []string{"TLS handshake timeout from 198.51.100.7"}},
		"container":         {"container=caddy", []string{"TLS handshake timeout from 198.51.100.7"}},
		"span":              {"span=span1", []string{"smtp session end", "smtp session start"}},
		"time range":        {"from=" + url.QueryEscape(from) + "&to=" + url.QueryEscape(s.now.Add(-90*time.Minute).Format(time.RFC3339)), []string{"smtp session failed", "smtp session start"}},
		"limit":             {"limit=1", []string{"smtp session end"}},
	} {
		code, got := s.search(s.operator, tc.query)
		if code != http.StatusOK || !slices.Equal(messages(got.Lines), append([]string{}, tc.want...)) && len(got.Lines)+len(tc.want) > 0 {
			t.Errorf("%s: %d %v, want %v", name, code, messages(got.Lines), tc.want)
		}
	}
}

func TestLogSearchRejectsBadInput(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	for name, query := range map[string]string{
		"time":             "from=yesterday",
		"to before from":   "from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z",
		"regex":            "regex=(",
		"regex too long":   "regex=" + strings.Repeat("a", 1001),
		"severity":         "severity=loud",
		"severity range":   "severity=8",
		"field no value":   "field=remoteIp",
		"field no name":    "field=%3Dx",
		"limit zero":       "limit=0",
		"limit too big":    "limit=5001",
		"limit not number": "limit=many",
		"cursor":           "cursor=nonsense",
		"facet limit":      "facetLimit=0",
	} {
		for _, path := range []string{"/api/logs?", "/api/logs/facets?"} {
			if path == "/api/logs/facets?" && (strings.HasPrefix(name, "limit") || name == "cursor") {
				continue // facets ignore these
			}
			if code := s.operator.do("GET", path+query, "").Code; code != http.StatusBadRequest {
				t.Errorf("%s %s: %d, want 400", name, path, code)
			}
		}
	}
	if code := s.operator.do("GET", "/api/logs/tail?after=nonsense", "").Code; code != http.StatusBadRequest {
		t.Errorf("tail with a bad cursor: %d", code)
	}
}

func TestLogSearchCursorStaysPutWhileLinesArrive(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	_, first := s.search(s.operator, "limit=2")
	if len(first.Lines) != 2 || first.Next == "" {
		t.Fatalf("first page: %v next %q", messages(first.Lines), first.Next)
	}
	// New lines arrive, one newer than everything and one filed in the past.
	s.append(
		logstore.LogLine{Time: s.now, Source: "ds-otlp", Host: "mail", App: "stalwart", Message: "arrived newest"},
		logstore.LogLine{Time: s.now.Add(-150 * time.Minute), Source: "ds-otlp", Host: "mail", App: "stalwart", Message: "arrived late"},
	)
	_, second := s.search(s.operator, "limit=10&cursor="+url.QueryEscape(first.Next))
	got := append(messages(first.Lines), messages(second.Lines)...)
	want := []string{"smtp session end", "smtp session failed", "arrived late", "smtp session start", "TLS handshake timeout from 198.51.100.7"}
	// "arrived late" files after the cursor and shows up; "arrived newest" files before it and does not, so no line repeats.
	if !slices.Equal(got, want) {
		t.Errorf("pages: %v, want %v", got, want)
	}
	if second.Next != "" {
		t.Errorf("last page has a cursor: %q", second.Next)
	}
}

func TestLogSearchHidesFlowmonLinesWithoutSystemLogs(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	for who, c := range map[string]*client{"operator": s.operator, "admin": s.admin} {
		for _, q := range []string{"", "source=" + logstore.FlowmonSource, "q=collector"} {
			_, got := s.search(c, q)
			seen := slices.Contains(messages(got.Lines), "collector started")
			if want := who == "admin"; seen != want {
				t.Errorf("%s %q: sees Flowmon line = %v, want %v", who, q, seen, want)
			}
		}
		var f logFacetsJSON
		_ = json.Unmarshal(c.do("GET", "/api/logs/facets", "").Body.Bytes(), &f)
		hasFlowmon := slices.ContainsFunc(f.Sources, func(x facetJSON) bool { return x.Value == logstore.FlowmonSource })
		if hasFlowmon != (who == "admin") {
			t.Errorf("%s facets list Flowmon: %v", who, hasFlowmon)
		}
	}
	s.append(logstore.LogLine{Time: s.now, Source: logstore.FlowmonSource, SpanID: "span1", Message: "internal span line"})
	for who, c := range map[string]*client{"operator": s.operator, "admin": s.admin} {
		var out logSessionJSON
		_ = json.Unmarshal(c.do("GET", "/api/logs/session/span1", "").Body.Bytes(), &out)
		if got := slices.Contains(messages(out.Lines), "internal span line"); got != (who == "admin") {
			t.Errorf("%s session shows the Flowmon line: %v", who, got)
		}
	}
	// A token carries system:logs only if its owner's role has it and it was asked for.
	secret, _ := issue(t, s.admin, "logs", "30d", "read", "logs:read")
	c := &client{t: t, h: s.h}
	var got logSearchJSON
	_ = json.Unmarshal(c.do("GET", "/api/logs?q=collector", "", "Authorization", "Bearer "+secret).Body.Bytes(), &got)
	if len(got.Lines) != 0 {
		t.Errorf("a token without system:logs sees %v", messages(got.Lines))
	}
}

func TestLogSearchExcludeSourceLeavesLinesOutForAnyone(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	for who, c := range map[string]*client{"operator": s.operator, "admin": s.admin} {
		_, got := s.search(c, "excludeSource="+logstore.FlowmonSource)
		if slices.Contains(messages(got.Lines), "collector started") {
			t.Errorf("%s: excludeSource=flowmon still shows Flowmon's line", who)
		}
		if len(got.Lines) == 0 {
			t.Errorf("%s: excludeSource=flowmon left out every line", who)
		}
	}
	// What is excluded stays out whatever source asks for.
	_, got := s.search(s.admin, "source="+logstore.FlowmonSource+"&excludeSource="+logstore.FlowmonSource)
	if len(got.Lines) != 0 {
		t.Errorf("source and excludeSource of the same Data Source show %v", messages(got.Lines))
	}
}

func TestLogFacets(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	w := s.operator.do("GET", "/api/logs/facets?host=pod1", "")
	var f logFacetsJSON
	if err := json.Unmarshal(w.Body.Bytes(), &f); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	// Hosts ignore their own selection; the other lists follow it.
	if !slices.Equal(f.Hosts, []facetJSON{{"mail", 3}, {"pod1", 1}}) ||
		!slices.Equal(f.Apps, []facetJSON{{"caddy", 1}}) ||
		!slices.Equal(f.Units, []facetJSON{{"caddy.service", 1}}) ||
		!slices.Equal(f.Containers, []facetJSON{{"caddy", 1}}) ||
		!slices.Equal(f.Sources, []facetJSON{{"ds-journal", 1}}) ||
		len(f.CutShort) != 0 {
		t.Errorf("%s", w.Body.String())
	}
	if !strings.Contains(s.operator.do("GET", "/api/logs/facets?host=nope", "").Body.String(), `"apps":[]`) {
		t.Error("an empty list must be [], not null")
	}
}

func TestLogSession(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	var out logSessionJSON
	w := s.operator.do("GET", "/api/logs/session/span1", "")
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if !slices.Equal(messages(out.Lines), []string{"smtp session start", "smtp session end"}) || out.SpanID != "span1" || len(out.CutShort) != 0 {
		t.Errorf("%s", w.Body.String())
	}
	if w := s.operator.do("GET", "/api/logs/session/unknown", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"lines":[]`) {
		t.Errorf("unknown span: %d %s", w.Code, w.Body.String())
	}
}

func TestLogSearchLimitsReportInsteadOfFailing(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{RegexMaxRange: 24 * time.Hour})
	s.seed()
	// The regex reaches back 24 hours only; the 30-hour-old line is not searched.
	code, got := s.search(s.operator, "regex=timeout")
	if code != http.StatusOK || len(got.Lines) != 0 || !slices.Equal(got.CutShort, []string{"regexRange"}) || got.Searched == nil ||
		!got.Searched.From.Equal(s.now.Add(-24*time.Hour)) || !got.Searched.To.Equal(s.now) {
		t.Errorf("regex over a long range: %d %+v", code, got)
	}
	// Within the cap nothing is cut, and plain text has no cap.
	if _, got := s.search(s.operator, "regex=session&from="+url.QueryEscape(s.now.Add(-5*time.Hour).Format(time.RFC3339))); len(got.CutShort) != 0 || len(got.Lines) != 3 {
		t.Errorf("regex in range: %+v", got)
	}
	if _, got := s.search(s.operator, "q=timeout"); len(got.CutShort) != 0 || len(got.Lines) != 1 {
		t.Errorf("text: %+v", got)
	}

	// The count for a delete covers the delete's whole range, as the delete itself does.
	for query, want := range map[string]string{
		"regex=timeout":                `{"count":0,"cutShort":["regexRange"]}`,
		"regex=timeout&forDelete=true": `{"count":1,"cutShort":[]}`,
	} {
		if w := s.operator.do("GET", "/api/logs/count?"+query, ""); strings.TrimSpace(w.Body.String()) != want {
			t.Errorf("count of %s: %d %s, want %s", query, w.Code, w.Body.String(), want)
		}
	}

	// A query that runs out of time answers 200 with what it has.
	slow := newLogServer(t, LogSearchLimits{Timeout: time.Nanosecond})
	slow.seed()
	code, got = slow.search(slow.operator, "")
	if code != http.StatusOK || !slices.Equal(got.CutShort, []string{"timeout"}) || got.Next == "" {
		t.Errorf("timeout: %d %+v", code, got)
	}
	for _, path := range []string{"/api/logs/facets", "/api/logs/session/span1"} {
		if w := slow.operator.do("GET", path, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cutShort":["timeout"]`) {
			t.Errorf("%s timeout: %d %s", path, w.Code, w.Body.String())
		}
	}
}

// readEvents reads the SSE stream's events of lines, closing when the body does.
func readEvents(t *testing.T, body *bufio.Scanner) <-chan []logLineJSON {
	out := make(chan []logLineJSON, 16)
	go func() {
		defer close(out)
		event := ""
		for body.Scan() {
			if name, ok := strings.CutPrefix(body.Text(), "event: "); ok {
				event = name
			}
			if data, ok := strings.CutPrefix(body.Text(), "data: "); ok && event == "lines" {
				var ls []logLineJSON
				if err := json.Unmarshal([]byte(data), &ls); err != nil {
					t.Errorf("bad event %q: %v", data, err)
					return
				}
				out <- ls
			}
		}
	}()
	return out
}

func TestLogTailDeliversNewLinesAndEndsWithTheClient(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{TailPoll: 50 * time.Millisecond})
	s.seed()
	ended := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if strings.HasPrefix(r.URL.Path, "/api/logs/tail") {
				close(ended)
			}
		}()
		s.h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/logs/tail?backlog=2&host=mail&q=smtp", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("%d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	events := readEvents(t, bufio.NewScanner(resp.Body))
	next := func() []logLineJSON {
		select {
		case ls := <-events:
			return ls
		case <-time.After(2 * time.Second):
			t.Fatal("no event within 2 seconds")
			return nil
		}
	}
	// The backlog is the newest lines that match, oldest first.
	if got := messages(next()); !slices.Equal(got, []string{"smtp session failed", "smtp session end"}) {
		t.Errorf("backlog %v", got)
	}
	// A line that doesn't match the filter is not sent; one that does arrives in time.
	s.append(logstore.LogLine{Time: s.now, Source: "ds-journal", Host: "pod1", Message: "smtp elsewhere"})
	start := time.Now()
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Host: "mail", Message: "smtp fresh"})
	if got := messages(next()); !slices.Equal(got, []string{"smtp fresh"}) {
		t.Errorf("new line: %v", got)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("delivered after %s", d)
	}

	cancel()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("the handler kept running after the client went away")
	}
}

func TestLogTailResumesFromLastEventID(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{TailPoll: 20 * time.Millisecond})
	s.seed()
	srv := httptest.NewServer(s.h)
	defer srv.Close()
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")
	open := func(query, lastID string) (*http.Response, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/logs/tail?"+query, nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp, cancel
	}
	resp, cancel := open("backlog=0", "")
	sc := bufio.NewScanner(resp.Body)
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Message: "one"})
	id := untilEvent(t, sc, "lines")
	cancel()
	resp.Body.Close()
	if id == "" {
		t.Fatal("no event id")
	}
	// While disconnected, a line arrives; reconnecting with the id gets it, and not "one".
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Message: "two"})
	resp, cancel = open("", id)
	defer cancel()
	defer resp.Body.Close()
	select {
	case ls := <-readEvents(t, bufio.NewScanner(resp.Body)):
		if got := messages(ls); !slices.Equal(got, []string{"two"}) {
			t.Errorf("resumed with %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event after resuming")
	}
}
