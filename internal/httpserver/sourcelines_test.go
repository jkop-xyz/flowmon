package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

type fakePurges struct{ asked []string }

func (f *fakePurges) Add(_ context.Context, source string, _ time.Time) error {
	f.asked = append(f.asked, source)
	return nil
}
func (f *fakePurges) Wait(context.Context, string) bool { return true }

func TestDeletingADataSourcesLines(t *testing.T) {
	for _, c := range []struct {
		path   string
		status int
		asked  string
	}{
		{"/api/sources/abc", http.StatusNoContent, ""},
		{"/api/sources/abc?lines=true", http.StatusOK, "abc"},
		{"/api/sources/gone/lines", http.StatusOK, "gone"},
		{"/api/sources/abc/lines", http.StatusConflict, ""}, // it still collects
		{"/api/sources/" + logstore.FlowmonSource + "/lines", http.StatusBadRequest, ""},
	} {
		p := &fakePurges{}
		h := New(Options{UI: builtUI, Sources: fakeSourceList{{Source: datasource.Source{ID: "abc", Kind: "syslog"}}}, LogStore: &LogStoreOptions{Purges: p}})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, c.path, nil))
		if rec.Code != c.status || strings.Join(p.asked, ",") != c.asked {
			t.Errorf("DELETE %s: %d %s, purged %q; want %d and %q", c.path, rec.Code, rec.Body, p.asked, c.status, c.asked)
		}
	}
}
