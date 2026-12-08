package journalupload_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/journalupload"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
)

const key = "flm_test-key_with-dash"

type sink struct {
	mu    sync.Mutex
	lines []logstore.LogLine
	err   error
	calls int
}

func (s *sink) Append(source string, lines []logstore.LogLine) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return s.err
	}
	for _, l := range lines {
		l.Source = source
		s.lines = append(s.lines, l)
	}
	return nil
}

func (s *sink) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range s.lines {
		out = append(out, l.Message)
	}
	return out
}

type reporter struct {
	mu      sync.Mutex
	details []string
}

func (r *reporter) Succeeded(d string) { r.mu.Lock(); r.details = append(r.details, d); r.mu.Unlock() }
func (r *reporter) Failed(error)       {}
func (r *reporter) Warn([]string)      {}

// start runs one Source with the key and returns the receiver's server.
func start(t *testing.T, opts journalupload.Options) (*httptest.Server, *reporter, *bytes.Buffer) {
	t.Helper()
	logs := &bytes.Buffer{}
	opts.Logger = slog.New(slog.NewTextHandler(logs, nil))
	k := journalupload.New(opts)
	rep := &reporter{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		k.Run(ctx, datasource.Source{ID: "src1", Settings: datasource.Settings{"key": key}}, rep)
		close(done)
	}()
	srv := httptest.NewServer(k.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if resp := post(t, srv, key, ""); resp.StatusCode == http.StatusAccepted {
			return srv, rep, logs
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the Source never started")
	return nil, nil, nil
}

func post(t *testing.T, srv *httptest.Server, k, body string) *http.Response {
	t.Helper()
	return postType(t, srv, k, journalupload.ContentType, body)
}

func postType(t *testing.T, srv *httptest.Server, k, ct, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(srv.URL+"/journal/"+k+"/upload", ct, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// entries makes the export of lines numbered from..to, as one journal.
func entries(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "__CURSOR=s=5e1d;i=%x;b=b00t;m=%x;t=%x;x=aa\n__REALTIME_TIMESTAMP=%d\n_HOSTNAME=pod1.example.test\n"+
			"SYSLOG_IDENTIFIER=conmon\n_SYSTEMD_UNIT=web.service\nCONTAINER_NAME=systemd-web\nPRIORITY=6\nMESSAGE=line %d\n\n",
			i, i, 1_700_000_000_000_000+int64(i), 1_700_000_000_000_000+int64(i), i)
	}
	return b.String()
}

func TestStoresEntriesWithTheirFields(t *testing.T) {
	s := &sink{}
	srv, rep, _ := start(t, journalupload.Options{Sink: s})
	resp := post(t, srv, key, entries(1, 3))
	if resp.StatusCode != http.StatusAccepted {
		t.Fatal(resp.StatusCode)
	}
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3" {
		t.Fatalf("messages = %s", got)
	}
	l := s.lines[0]
	if l.Source != "src1" || l.Host != "pod1.example.test" || l.App != "conmon" || l.Unit != "web.service" ||
		l.Container != "systemd-web" || l.Severity != logstore.Info || l.Sender != "127.0.0.1" ||
		!l.Time.Equal(time.UnixMicro(1_700_000_000_000_001)) || l.Fields["__CURSOR"] == "" {
		t.Errorf("line = %+v", l)
	}
	if last := rep.details[len(rep.details)-1]; last != "3 lines in the last minute" {
		t.Errorf("health detail %q", last)
	}
}

func TestChunkedUploadInSeveralBatches(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s, BatchLines: 4})
	pr, pw := io.Pipe()
	go func() {
		for i := 1; i <= 10; i++ {
			io.WriteString(pw, entries(i, i)) // one chunk per entry
		}
		pw.Close()
	}()
	req, _ := http.NewRequest("POST", srv.URL+"/journal/"+key+"/upload", pr)
	req.Header.Set("Content-Type", journalupload.ContentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("%v %v", resp, err)
	}
	if len(s.messages()) != 10 || s.calls != 3 {
		t.Errorf("%d lines in %d batches", len(s.messages()), s.calls)
	}
}

func TestWrongKey(t *testing.T) {
	s := &sink{}
	srv, _, logs := start(t, journalupload.Options{Sink: s})
	for name, k := range map[string]string{"other": "flm_other", "prefix": key[:len(key)-1], "longer": key + "x", "empty": "x"} {
		resp := post(t, srv, k, entries(1, 1))
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 401 {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
		if strings.Contains(string(body), k) || strings.Contains(string(body), key) {
			t.Errorf("%s: the answer repeats a key: %q", name, body)
		}
	}
	if len(s.lines) != 0 {
		t.Errorf("stored %v", s.messages())
	}
	if strings.Contains(logs.String(), "flm_other") {
		t.Errorf("log: %s", logs)
	}
}

func TestTheKeyIsNeverLoggedOrAnswered(t *testing.T) {
	s := &sink{}
	srv, _, logs := start(t, journalupload.Options{Sink: s, MaxNewBytes: 10})
	for _, body := range []string{"not an export\n", entries(1, 1), entries(1, 1)[:30]} {
		resp := post(t, srv, key, body)
		got, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(got), key) {
			t.Errorf("answer %q", got)
		}
	}
	s.err = &logstore.FullError{RetryAfter: time.Second}
	resp := post(t, srv, key, entries(5, 5))
	got, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(got), key) || strings.Contains(logs.String(), key) {
		t.Errorf("answer %q, log %s", got, logs)
	}
}

func TestWrongContentType(t *testing.T) {
	srv, _, _ := start(t, journalupload.Options{Sink: &sink{}})
	if resp := postType(t, srv, key, "application/json", entries(1, 1)); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("%d", resp.StatusCode)
	}
}

func TestMalformedBody(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	if resp := post(t, srv, key, "garbage without equals\n\n"); resp.StatusCode != 400 {
		t.Errorf("garbage: %d", resp.StatusCode)
	}
	if resp := post(t, srv, key, entries(1, 1)+"MESSAGE=never ended"); resp.StatusCode != 400 {
		t.Errorf("an entry cut short: %d", resp.StatusCode)
	}
	if got := s.messages(); len(got) != 0 {
		t.Errorf("stored %v", got)
	}
}

func TestOversizedBody(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s, MaxNewBytes: 700, BatchLines: 2})
	// Each entry is about 230 bytes; 8 of them are over the limit.
	if resp := post(t, srv, key, entries(1, 8)); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("%d", resp.StatusCode)
	}
	stored := len(s.messages())
	if stored == 0 || stored >= 8 {
		t.Fatalf("stored %d of 8 before the limit", stored)
	}
	// The uploader sends it again from the start: what is stored costs nothing, so each
	// attempt gets further, and the backlog arrives.
	for range 10 {
		if post(t, srv, key, entries(1, 8)).StatusCode == http.StatusAccepted {
			break
		}
	}
	if got := s.messages(); len(got) != 8 {
		t.Errorf("stored %d: %v", len(got), got)
	}
}

func TestFullQueueAnswers503AndTheResendStoresEverything(t *testing.T) {
	s := &sink{err: &logstore.FullError{RetryAfter: 1500 * time.Millisecond}}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	resp := post(t, srv, key, entries(1, 3))
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "2" {
		t.Fatalf("%d Retry-After %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	s.err = logstore.ErrTooLarge
	if resp := post(t, srv, key, entries(1, 3)); resp.StatusCode != 413 {
		t.Errorf("a batch larger than the queue: %d", resp.StatusCode)
	}
	s.err = nil
	if resp := post(t, srv, key, entries(1, 3)); resp.StatusCode != 202 {
		t.Fatal(resp.StatusCode)
	}
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3" {
		t.Errorf("stored %s", got)
	}
}

func TestResentBatchStoresNothingTwice(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	post(t, srv, key, entries(1, 5))
	// The uploader never got the answer, so it sends the batch again, and more.
	if resp := post(t, srv, key, entries(3, 8)); resp.StatusCode != 202 {
		t.Fatal(resp.StatusCode)
	}
	post(t, srv, key, entries(1, 8))
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3|line 4|line 5|line 6|line 7|line 8" {
		t.Errorf("stored %s", got)
	}
}

func TestAResendAfterTheQueueFilledUpHalfwayThroughARequest(t *testing.T) {
	s := &sink{}
	// The queue takes the first batch, then fills up.
	failAfter := &failingSink{sink: s, okCalls: 1}
	srv, _, _ := start(t, journalupload.Options{Sink: failAfter, BatchLines: 2})
	if resp := post(t, srv, key, entries(1, 6)); resp.StatusCode != 503 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2" {
		t.Fatalf("stored %s", got)
	}
	failAfter.okCalls = 100
	post(t, srv, key, entries(1, 6))
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3|line 4|line 5|line 6" {
		t.Errorf("stored %s", got)
	}
}

type failingSink struct {
	*sink
	okCalls int
}

func (f *failingSink) Append(source string, lines []logstore.LogLine) error {
	if f.okCalls <= 0 {
		return &logstore.FullError{RetryAfter: time.Second}
	}
	f.okCalls--
	return f.sink.Append(source, lines)
}

func TestTwoUploadsOfTheSameEntriesAtOnceStoreThemOnce(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s, BatchLines: 3})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			post(t, srv, key, entries(1, 30))
		}()
	}
	wg.Wait()
	if n := len(s.messages()); n != 30 {
		t.Errorf("stored %d lines", n)
	}
}

func TestEntriesWithoutACursorAreAllStored(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	body := "MESSAGE=a\n\nMESSAGE=a\n\n"
	post(t, srv, key, body)
	post(t, srv, key, body)
	if n := len(s.messages()); n != 4 {
		t.Errorf("stored %d", n)
	}
}

func TestAnotherJournalOrARestoredMachineIsNotDropped(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	post(t, srv, key, entries(1, 5))
	// Another journal, with the same seqnums.
	other := strings.ReplaceAll(entries(1, 2), "s=5e1d", "s=0ther")
	post(t, srv, key, other)
	// The same journal restored from a backup: old seqnums, but later times.
	restored := strings.ReplaceAll(strings.ReplaceAll(entries(3, 3), "MESSAGE=line 3", "MESSAGE=restored"), "t=", "t=f")
	post(t, srv, key, restored)
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3|line 4|line 5|line 1|line 2|restored" {
		t.Errorf("stored %s", got)
	}
}

func TestEndToEndAcrossAFlowmonRestart(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/logs.duckdb"
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.UnixMicro(1_700_000_100_000_000).UTC()
	// run starts Flowmon's receiver on the Log Store at path, as main does, and stops it again.
	run := func(body func(srv *httptest.Server)) {
		eng, err := logduckdb.Open(ctx, path, logduckdb.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: quiet, Now: func() time.Time { return now }})
		recent := func(ctx context.Context, source string) ([]logstore.LogLine, error) {
			page, err := eng.Tail(ctx, logstore.Filter{Sources: []string{source}, Limit: logstore.MaxLimit}, "")
			return page.Lines, err
		}
		srv, _, _ := start(t, journalupload.Options{Sink: q, Recent: recent, Logger: quiet})
		body(srv)
		if err := q.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run(func(srv *httptest.Server) { post(t, srv, key, entries(1, 6)) })
	// Flowmon was off while lines 7 to 10 were written; the uploader, which saved its
	// cursor after line 4, sends everything since.
	run(func(srv *httptest.Server) {
		if resp := post(t, srv, key, entries(5, 10)); resp.StatusCode != 202 {
			t.Fatal(resp.StatusCode)
		}
	})
	eng, err := logduckdb.Open(ctx, path, logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	page, err := eng.Search(ctx, logstore.Filter{Sources: []string{"src1"}, Limit: 100}, "")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, l := range page.Lines {
		seen[l.Message]++
	}
	if len(page.Lines) != 10 {
		t.Fatalf("stored %d lines: %v", len(page.Lines), seen)
	}
	for i := 1; i <= 10; i++ {
		if seen[fmt.Sprintf("line %d", i)] != 1 {
			t.Errorf("line %d stored %d times", i, seen[fmt.Sprintf("line %d", i)])
		}
	}
}
