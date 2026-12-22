package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"testing"
)

// A query the client gave up on, such as a search overtaken by the next keystroke, is not an error to log.
func TestQueryErrorLogsNoCanceledQuery(t *testing.T) {
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))
	if !queryError(httptest.NewRecorder(), logger, "search", fmt.Errorf("dns: %w", context.Canceled)) {
		t.Fatal("a canceled query must still end the response")
	}
	if logged.Len() != 0 {
		t.Errorf("logged %q for a canceled query", logged.String())
	}
	queryError(httptest.NewRecorder(), logger, "search", errors.New("disk full"))
	if logged.Len() == 0 {
		t.Error("a real failure must still be logged")
	}
}
