package httpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// shutsDown stops srv as Flowmon does: stopping ends first, then the server waits for the
// requests that are open. A test that fails here waited the whole minute.
func shutsDown(t *testing.T, srv *httptest.Server, stop context.CancelFunc) {
	t.Helper()
	stop()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := srv.Config.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func getAs(t *testing.T, url, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestAnOpenLiveTailEndsWhenFlowmonStops(t *testing.T) {
	stopping, stop := context.WithCancel(context.Background())
	defer stop()
	s := newLogServer(t, LogSearchLimits{TailPoll: 20 * time.Millisecond}, func(o *Options) { o.Stopping = stopping })
	s.seed()
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")
	srv := httptest.NewServer(s.h)
	resp := getAs(t, srv.URL+"/api/logs/tail", secret)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("open tail: %d", resp.StatusCode)
	}
	shutsDown(t, srv, stop)
	if body, err := io.ReadAll(resp.Body); err != nil || !strings.Contains(string(body), "smtp session end") {
		t.Errorf("the stream ended with %v after %q", err, body)
	}
}

// The first read of a tail can take long, and ends too.
func TestALiveTailThatIsStartingEndsWhenFlowmonStops(t *testing.T) {
	stopping, stop := context.WithCancel(context.Background())
	defer stop()
	started := make(chan struct{})
	s := newLogServer(t, LogSearchLimits{Timeout: time.Hour}, func(o *Options) {
		o.Stopping = stopping
		o.LogStore.Engine = slowScan{o.LogStore.Engine, func() { close(started) }}
	})
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")
	srv := httptest.NewServer(s.h)
	code := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("GET", srv.URL+"/api/logs/tail?q=smtp", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			code <- 0
			return
		}
		resp.Body.Close()
		code <- resp.StatusCode
	}()
	<-started
	shutsDown(t, srv, stop)
	if got := <-code; got != http.StatusServiceUnavailable {
		t.Errorf("answered %d", got)
	}
}

func backupServer(t *testing.T, stopping context.Context) (*httptest.Server, *storetest.Stores, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "flows.duckdb")
	store, err := storetest.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	c, _ := newAuthServer(t, func(o *Options) {
		o.Stopping = stopping
		o.FlowStore = &FlowStoreOptions{Store: store.File, Cap: &store.Cap, Data: store, Engine: "duckdb", Path: path, BackupToken: "b4ckup"}
	})
	return httptest.NewServer(c.h), store, dir
}

// A backup that is being sent is cut short, so the client sees that it isn't whole, and
// leaves nothing behind.
func TestABackupDownloadIsCutWhenFlowmonStops(t *testing.T) {
	stopping, stop := context.WithCancel(context.Background())
	defer stop()
	srv, store, dir := backupServer(t, stopping)
	// More than the sockets' buffers hold, so that sending waits for the client to read.
	if _, err := store.File.DB().Exec(`CREATE TABLE big AS SELECT random() AS a, random() AS b FROM range(5000000)`); err != nil {
		t.Fatal(err)
	}
	resp := getAs(t, srv.URL+"/api/flow-store/backup", "b4ckup")
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 32<<20 {
		t.Fatalf("backup: %d, %d bytes", resp.StatusCode, resp.ContentLength)
	}
	shutsDown(t, srv, stop)
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Errorf("the client took %d of %d bytes for the whole backup", n, resp.ContentLength)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".flows-snapshot-*")); len(left) != 0 {
		t.Errorf("snapshot files left: %v", left)
	}
}

func TestABackupThatIsNotReadyWhenFlowmonStopsSaysSo(t *testing.T) {
	stopping, stop := context.WithCancel(context.Background())
	stop() // before the snapshot is complete
	srv, _, _ := backupServer(t, stopping)
	defer srv.Close()
	resp := getAs(t, srv.URL+"/api/flow-store/backup", "b4ckup")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || !strings.Contains(string(body), "Flowmon is stopping") {
		t.Errorf("%d %v %.200s", resp.StatusCode, resp.Header, body)
	}
}
