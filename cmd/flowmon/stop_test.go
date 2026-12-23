package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A request that doesn't end is cut off, and Flowmon still ends as it should: a service
// manager takes another exit code for a failure.
func TestARequestThatStaysOpenIsNoFailureOfTheStop(t *testing.T) {
	opened, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		close(opened)
		<-release
	}))
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	<-opened
	if err := stopServer(srv.Config, 50*time.Millisecond, slog.New(slog.DiscardHandler)); err != nil {
		t.Errorf("stopping: %v", err)
	}
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("the client took the cut answer for a whole one")
	}
}
