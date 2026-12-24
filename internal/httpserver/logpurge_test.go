package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

type fakePurges struct {
	asked   []string
	filters []logstore.Filter
	// going is a delete that isn't done.
	going string
}

func (f *fakePurges) AddSource(_ context.Context, source string, _ time.Time) (string, error) {
	f.asked = append(f.asked, source)
	return source, nil
}
func (f *fakePurges) Add(_ context.Context, lines logstore.Filter, _ time.Time) (string, error) {
	f.filters = append(f.filters, lines)
	return "some", nil
}
func (f *fakePurges) Wait(_ context.Context, id string) (int64, bool, error) {
	switch id {
	case "lost":
		return 0, false, logstore.ErrNoPurge
	case f.going:
		return 0, false, nil
	}
	return 7, true, nil
}

func TestFollowingADelete(t *testing.T) {
	for _, c := range []struct {
		method, path, going string
		status              int
		body                string
	}{
		{http.MethodDelete, "/api/logs?source=abc", "some", http.StatusOK, `{"done":false,"lines":0,"id":"some"}`},
		{http.MethodGet, "/api/logs/deletes/some", "some", http.StatusOK, `{"done":false,"lines":0,"id":"some"}`},
		{http.MethodGet, "/api/logs/deletes/some", "", http.StatusOK, `{"done":true,"lines":7}`},
		{http.MethodGet, "/api/logs/deletes/lost", "", http.StatusNotFound, ""},
	} {
		h := New(Options{UI: builtUI, LogStore: &LogStoreOptions{Engine: logstore.Unavailable(errors.New("closed")), Purges: &fakePurges{going: c.going}}})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.status || c.body != "" && strings.TrimSpace(rec.Body.String()) != c.body {
			t.Errorf("%s %s: %d %s; want %d %s", c.method, c.path, rec.Code, rec.Body, c.status, c.body)
		}
	}
}

// forgetQueue notes whose counts are forgotten.
type forgetQueue struct {
	fakeQueue
	forgot []string
}

func (q *forgetQueue) Forget(source string) { q.forgot = append(q.forgot, source) }

func TestDeletingSomeLines(t *testing.T) {
	for query, want := range map[string]*logstore.Filter{
		"source=abc": {Sources: []string{"abc"}},
		"source=abc&atMost=info&q=packet&to=2026-12-01T00:00:00Z": {Sources: []string{"abc"}, Text: "packet",
			AtMost: new(logstore.Info), To: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		"source=abc&anywhere=imaps&to=2026-12-01T00:00:00Z": {Sources: []string{"abc"}, Anywhere: "imaps", To: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		"source=abc&source=def&to=2026-12-01T00:00:00Z":     {Sources: []string{"abc", "def"}, To: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		"":                             nil,
		"q=packet":                     nil,
		"source=abc&source=flowmon":    nil,
		"source=flowmon":               nil,
		"source=abc&excludeSource=abc": nil,
		"source=abc&atMost=loud":       nil,
		"source=abc&regex=(":           nil,
	} {
		p := &fakePurges{}
		h := New(Options{UI: builtUI, LogStore: &LogStoreOptions{Engine: logstore.Unavailable(errors.New("closed")), Purges: p}})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/logs?"+query, nil))
		if want == nil {
			if rec.Code != http.StatusBadRequest || p.filters != nil {
				t.Errorf("DELETE /api/logs?%s: %d %s, asked for %v; want 400", query, rec.Code, rec.Body, p.filters)
			}
			continue
		}
		if rec.Code != http.StatusOK || rec.Body.String() != "{\"done\":true,\"lines\":7}\n" || len(p.filters) != 1 {
			t.Errorf("DELETE /api/logs?%s: %d %s, asked for %v", query, rec.Code, rec.Body, p.filters)
			continue
		}
		got := p.filters[0]
		got.ExcludeSources = nil
		if !reflect.DeepEqual(got, *want) {
			t.Errorf("DELETE /api/logs?%s: asked for %+v, want %+v", query, got, *want)
		}
	}
}

func TestDeletingADataSourcesLines(t *testing.T) {
	for _, c := range []struct {
		path   string
		status int
		asked  string
	}{
		{"/api/sources/abc", http.StatusNoContent, ""},
		{"/api/sources/abc?lines=true", http.StatusOK, "abc"},
		{"/api/logs?source=gone", http.StatusOK, "gone"},
		{"/api/logs?source=gone&q=x", http.StatusOK, ""}, // some of them
		{"/api/logs?source=abc", http.StatusOK, ""},      // it still collects
	} {
		p, q := &fakePurges{}, &forgetQueue{}
		h := New(Options{UI: builtUI, Sources: fakeSourceList{{Source: datasource.Source{ID: "abc", Kind: "syslog"}}}, LogStore: &LogStoreOptions{Engine: logstore.Unavailable(errors.New("closed")), Queue: q, Purges: p}})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, c.path, nil))
		if rec.Code != c.status || strings.Join(p.asked, ",") != c.asked {
			t.Errorf("DELETE %s: %d %s, purged %q; want %d and %q", c.path, rec.Code, rec.Body, p.asked, c.status, c.asked)
		}
		if !slices.Equal(q.forgot, p.asked) {
			t.Errorf("DELETE %s: forgot the counts of %q, want %q", c.path, q.forgot, p.asked)
		}
	}
}
