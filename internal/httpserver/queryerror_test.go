package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	chproto "github.com/ClickHouse/clickhouse-go/v2/lib/proto"
)

// A query the client gave up on, such as a search overtaken by the next keystroke, is not an error to log.
func TestQueryErrorLogsNoCanceledQuery(t *testing.T) {
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))
	r := httptest.NewRequest("GET", "/", nil)
	if !queryError(httptest.NewRecorder(), r, logger, "search", fmt.Errorf("dns: %w", context.Canceled)) {
		t.Fatal("a canceled query must still end the response")
	}
	if logged.Len() != 0 {
		t.Errorf("logged %q for a canceled query", logged.String())
	}
	queryError(httptest.NewRecorder(), r, logger, "search", errors.New("disk full"))
	if logged.Len() == 0 {
		t.Error("a real failure must still be logged")
	}
}

// ClickHouse can report a cancel as its own exception, which doesn't wrap context.Canceled.
func TestQueryErrorTreatsAClickHouseCancelAsACancel(t *testing.T) {
	cancelled := fmt.Errorf("log search: %w", &chproto.Exception{Code: 394, Name: "DB::Exception", Message: "Query was cancelled"})
	gone, cancel := context.WithCancel(context.Background())
	cancel()

	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))
	w := httptest.NewRecorder()
	queryError(w, httptest.NewRequest("GET", "/", nil).WithContext(gone), logger, "log search", cancelled)
	if w.Code != http.StatusServiceUnavailable || logged.Len() != 0 {
		t.Errorf("a cancel after the client left: %d, logged %q", w.Code, logged.String())
	}

	// While the client still waits, the same exception is a failure: someone else cancelled the query.
	w = httptest.NewRecorder()
	queryError(w, httptest.NewRequest("GET", "/", nil), logger, "log search", cancelled)
	if w.Code != http.StatusInternalServerError || logged.Len() == 0 {
		t.Errorf("a cancel while the client waits: %d, logged %q", w.Code, logged.String())
	}
}
