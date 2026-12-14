package journalupload_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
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
	"github.com/jkop-xyz/flowmon/internal/logreceive"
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
func (r *reporter) Received(n int)     { r.Succeeded(fmt.Sprintf("%d lines in the last minute", n)) }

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
func entries(from, to int) string { return entriesOf("5e1d", "pod1.example.test", "aa", from, to) }

// entriesOf makes lines from..to of the journal seqnumID on host, with the given entry hash.
func entriesOf(seqnumID, host, hash string, from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "__CURSOR=s="+seqnumID+";i=%x;b=b00t;m=%x;t=%x;x="+hash+"\n__REALTIME_TIMESTAMP=%d\n_HOSTNAME="+host+"\n"+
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
	srv, _, logs := start(t, journalupload.Options{Sink: s, MaxNewBytes: 10, FullWait: -1})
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
	srv, _, _ := start(t, journalupload.Options{Sink: s, FullWait: -1})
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
	srv, _, _ := start(t, journalupload.Options{Sink: failAfter, BatchLines: 2, FullWait: -1})
	if resp := post(t, srv, key, entries(1, 6)); resp.StatusCode != 503 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2" {
		t.Fatalf("stored %s", got)
	}
	failAfter.allow(100)
	post(t, srv, key, entries(1, 6))
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3|line 4|line 5|line 6" {
		t.Errorf("stored %s", got)
	}
}

type failingSink struct {
	*sink
	gate    sync.Mutex
	okCalls int
}

func (f *failingSink) allow(n int) { f.gate.Lock(); f.okCalls = n; f.gate.Unlock() }

func (f *failingSink) Append(source string, lines []logstore.LogLine) error {
	f.gate.Lock()
	ok := f.okCalls > 0
	if ok {
		f.okCalls--
	}
	f.gate.Unlock()
	if !ok {
		return &logstore.FullError{RetryAfter: time.Second}
	}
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
		srv, _, _ := start(t, journalupload.Options{Sink: q, Store: eng, Logger: quiet})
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

func TestKeysAreRedactedBeforeTheyReachTheStore(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: logreceive.RedactingSink(s)})
	body := "__CURSOR=s=a;i=1;t=1;x=1\n" +
		"MESSAGE=Upload to http://192.0.2.5:19532/journal/flm_AbC123xyz-secret_secret_secret_abc/upload failed: Connection refused\n" +
		"_CMDLINE=/usr/lib/systemd/systemd-journal-upload --url=https://flowmon.example.test:443/journal/flm_AbC123xyz-secret_secret_secret_abc\n" +
		"_HOSTNAME=host-flm_AbC123xyz-secret_secret_secret_abc\n\n"
	if resp := post(t, srv, key, body); resp.StatusCode != 202 {
		t.Fatal(resp.StatusCode)
	}
	l := s.lines[0]
	all := l.Message + l.Host + l.Fields["_CMDLINE"]
	if strings.Contains(all, "AbC123xyz") {
		t.Errorf("a key reached the store: %+v", l)
	}
	if !strings.Contains(l.Message, "/journal/flm_[redacted]/upload failed") || !strings.Contains(l.Fields["_CMDLINE"], "--url=https://flowmon.example.test:443/journal/flm_[redacted]") {
		t.Errorf("the rest of the text is kept: %q %q", l.Message, l.Fields["_CMDLINE"])
	}
}

func TestAFullQueueIsWaitedFor(t *testing.T) {
	s := &sink{}
	flaky := &failingSink{sink: s, okCalls: 0}
	srv, _, _ := start(t, journalupload.Options{Sink: flaky, FullWait: 3 * time.Second})
	go func() {
		time.Sleep(300 * time.Millisecond)
		flaky.allow(100)
	}()
	begin := time.Now()
	if resp := post(t, srv, key, entries(1, 3)); resp.StatusCode != 202 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if time.Since(begin) < 250*time.Millisecond || len(s.messages()) != 3 {
		t.Errorf("answered after %s with %d lines", time.Since(begin), len(s.messages()))
	}
	// A queue that stays full is answered 503 once the wait is over, and stores nothing.
	stuck := &failingSink{sink: &sink{}}
	srv2, _, _ := start(t, journalupload.Options{Sink: stuck, FullWait: 300 * time.Millisecond})
	begin = time.Now()
	resp := post(t, srv2, key, entries(1, 3))
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" || time.Since(begin) < 250*time.Millisecond {
		t.Errorf("%d after %s", resp.StatusCode, time.Since(begin))
	}
}

func TestContentEncodingIsRefused(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	req, _ := http.NewRequest("POST", srv.URL+"/journal/"+key+"/upload", strings.NewReader(entries(1, 1)))
	req.Header.Set("Content-Type", journalupload.ContentType)
	req.Header.Set("Content-Encoding", "zstd")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnsupportedMediaType || len(s.lines) != 0 {
		t.Errorf("%v %v", resp, err)
	}
}

func TestABatchIsBoundedByBytes(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s, BatchBytes: 500})
	post(t, srv, key, entries(1, 9)) // about 230 bytes each
	if len(s.messages()) != 9 || s.calls < 3 {
		t.Errorf("%d lines in %d batches", len(s.messages()), s.calls)
	}
}

func TestEntriesWithoutACursorDontCountTowardsTheLimit(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s, MaxNewBytes: 10, BatchLines: 5})
	body := strings.Repeat("MESSAGE=some text without a cursor\n\n", 20)
	if resp := post(t, srv, key, body); resp.StatusCode != 202 || len(s.messages()) != 20 {
		t.Errorf("%d, %d lines", resp.StatusCode, len(s.messages()))
	}
}

func TestAForkedJournalIsNotDropped(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	post(t, srv, key, entries(1, 5))
	// The machine was reverted to a snapshot, and wrote another line 5 (another hash).
	fork := strings.ReplaceAll(entriesOf("5e1d", "pod1.example.test", "bb", 5, 5), "line 5", "forked 5")
	post(t, srv, key, fork)
	// The fork carries on with new seqnums; its resend is dropped again.
	post(t, srv, key, entriesOf("5e1d", "pod1.example.test", "bb", 5, 7))
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3|line 4|line 5|forked 5|line 6|line 7" {
		t.Errorf("stored %s", got)
	}
}

func TestStateIsRebuiltForAQuietJournalToo(t *testing.T) {
	ctx := context.Background()
	eng, err := logduckdb.Open(ctx, t.TempDir()+"/logs.duckdb", logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.UnixMicro(1_700_000_100_000_000).UTC()
	q := logstore.NewQueue(eng, logstore.QueueOptions{Logger: quiet, Now: func() time.Time { return now }, Capacity: 20000})
	defer q.Close(ctx)
	srv, _, _ := start(t, journalupload.Options{Sink: q, Store: eng, Logger: quiet})
	// One host sends a few lines, then another one sends more than a rebuild reads.
	post(t, srv, key, entriesOf("0a0a", "quiet.example.test", "aa", 1, 3))
	post(t, srv, key, entriesOf("0b0b", "busy.example.test", "aa", 1, logstore.MaxLimit+100))
	if err := q.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	// Flowmon restarts: a new receiver on the same store. The quiet host's uploader resends.
	srv2, _, _ := start(t, journalupload.Options{Sink: q, Store: eng, Logger: quiet})
	post(t, srv2, key, entriesOf("0a0a", "quiet.example.test", "aa", 1, 3))
	post(t, srv2, key, entriesOf("0b0b", "busy.example.test", "aa", logstore.MaxLimit, logstore.MaxLimit+100))
	if err := q.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	n, err := eng.Count(ctx, logstore.Filter{Sources: []string{"src1"}}, 0)
	if err != nil || n[0].Count != 3+logstore.MaxLimit+100 {
		t.Errorf("stored %v, %v", n, err)
	}
}

func TestAStoppedSourceIsForgotten(t *testing.T) {
	reads := 0
	store := &countingStore{reads: &reads}
	k := journalupload.New(journalupload.Options{Sink: &sink{}, Store: store, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	run := func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			k.Run(ctx, datasource.Source{ID: "src1", Settings: datasource.Settings{"key": key}}, &reporter{})
			close(done)
		}()
		for range 200 {
			if post(t, srv, key, entries(1, 1)).StatusCode == 202 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done
	}
	run()
	run()
	if reads != 2 {
		t.Errorf("the store was read %d times; a Source that stopped starts again from it", reads)
	}
}

type countingStore struct{ reads *int }

func (c *countingStore) Tail(context.Context, logstore.Filter, logstore.Cursor) (logstore.TailPage, error) {
	*c.reads++
	return logstore.TailPage{}, nil
}
func (c *countingStore) Facets(context.Context, logstore.Filter, int) (logstore.Facets, error) {
	return logstore.Facets{}, nil
}

func TestASlowResendOfStoredEntriesStillGetsAcross(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s, BatchLines: 1, ReadTimeout: 300 * time.Millisecond, MinRate: 500})
	post(t, srv, key, entries(1, 3))
	// After a failure the uploader sends again from where it saved: the entries stored
	// already come first, at a pace a slow link allows (several KB/s, with 100 ms
	// between writes, so a third of the 300 ms the request is given each time), and then the new ones.
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		for range 12 {
			time.Sleep(100 * time.Millisecond)
			io.WriteString(pw, entries(1, 3))
		}
		io.WriteString(pw, entries(4, 5))
	}()
	req, _ := http.NewRequest("POST", srv.URL+"/journal/"+key+"/upload", pr)
	req.Header.Set("Content-Type", journalupload.ContentType)
	begin := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("the slow resend failed after %s: %v %v", time.Since(begin), resp, err)
	}
	if time.Since(begin) < 1100*time.Millisecond {
		t.Errorf("finished after %s, so it wasn't slow", time.Since(begin))
	}
	if got := strings.Join(s.messages(), "|"); got != "line 1|line 2|line 3|line 4|line 5" {
		t.Errorf("stored %s", got)
	}
}

func TestASenderBelowTheRateIsCutOff(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s, BatchLines: 1, ReadTimeout: 300 * time.Millisecond, MinRate: 500})
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		body := entries(1, 1)
		for i := 0; i < len(body); i += 4 { // a trickle: 4 bytes every 150 ms is under 30 B/s
			time.Sleep(150 * time.Millisecond)
			if _, err := io.WriteString(pw, body[i:min(i+4, len(body))]); err != nil {
				return
			}
		}
	}()
	req, _ := http.NewRequest("POST", srv.URL+"/journal/"+key+"/upload", pr)
	req.Header.Set("Content-Type", journalupload.ContentType)
	begin := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err == nil && resp.StatusCode == http.StatusAccepted {
		t.Errorf("a trickle was accepted after %s", time.Since(begin))
	}
	if time.Since(begin) > 2*time.Second || len(s.messages()) != 0 {
		t.Errorf("took %s and stored %v", time.Since(begin), s.messages())
	}
}

func TestACancelledRequestStopsWaitingForTheSourceLock(t *testing.T) {
	// A request that waits for the Source while another reads the Log Store gives up when it is cancelled.
	release := make(chan struct{})
	store := &blockingStore{release: release, started: make(chan struct{})}
	k := journalupload.New(journalupload.Options{Sink: &sink{}, Store: store, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	go k.Run(context.Background(), datasource.Source{ID: "src1", Settings: datasource.Settings{"key": key}}, &reporter{})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	defer close(release)
	for range 200 {
		req, _ := http.NewRequest("POST", srv.URL+"/journal/"+key+"/upload", nil)
		if resp, err := http.DefaultClient.Do(req); err == nil && resp.StatusCode == 415 {
			break // the Source is running: it answered that this has no Content-Type
		}
		time.Sleep(5 * time.Millisecond)
	}
	go func() { post(t, srv, key, entries(1, 1)) }() // takes the lock and blocks reading the store
	<-store.started
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/journal/"+key+"/upload", strings.NewReader(entries(2, 2)))
	req.Header.Set("Content-Type", journalupload.ContentType)
	begin := time.Now()
	_, err := http.DefaultClient.Do(req)
	if err == nil || time.Since(begin) > time.Second {
		t.Errorf("err = %v after %s", err, time.Since(begin))
	}
	deadline := time.Now().Add(2 * time.Second)
	for store.waiting() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

type blockingStore struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
	mu      sync.Mutex
	n       int
}

func (b *blockingStore) waiting() int { b.mu.Lock(); defer b.mu.Unlock(); return b.n }

func (b *blockingStore) Tail(ctx context.Context, _ logstore.Filter, _ logstore.Cursor) (logstore.TailPage, error) {
	b.once.Do(func() { close(b.started) })
	b.mu.Lock()
	b.n++
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.n--; b.mu.Unlock() }()
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return logstore.TailPage{}, ctx.Err()
}

func (b *blockingStore) Facets(context.Context, logstore.Filter, int) (logstore.Facets, error) {
	return logstore.Facets{}, nil
}

func TestBinaryValuesAreRedactedBeforeTheyAreEncoded(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: logreceive.RedactingSink(s)})
	secret := "flm_AbC123xyz-secret_secret_secret_abc"
	var n [8]byte
	blob := []byte("--url=http://192.0.2.5:19532/journal/" + secret + "\xff\x00")
	binary.LittleEndian.PutUint64(n[:], uint64(len(blob)))
	msg := []byte("fetch failed \xff " + secret)
	var m [8]byte
	binary.LittleEndian.PutUint64(m[:], uint64(len(msg)))
	body := "__CURSOR=s=a;i=1;t=1;x=1\nBLOB\n" + string(n[:]) + string(blob) + "\nMESSAGE\n" + string(m[:]) + string(msg) + "\n\n"
	if resp := post(t, srv, key, body); resp.StatusCode != 202 {
		t.Fatal(resp.StatusCode)
	}
	l := s.lines[0]
	for name, v := range map[string]string{"BLOB": l.Fields["BLOB"], "MESSAGE field": l.Fields["MESSAGE"]} {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v, "base64:"))
		if err != nil || !strings.HasPrefix(v, "base64:") {
			t.Fatalf("%s = %q, %v", name, v, err)
		}
		if strings.Contains(string(raw), "secret_secret") || !strings.Contains(string(raw), "flm_[redacted]") {
			t.Errorf("%s decodes to %q", name, raw)
		}
	}
	if strings.Contains(l.Message, "secret_secret") {
		t.Errorf("message = %q", l.Message)
	}
}

func TestAJournalThatWentBackIsNotDropped(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, journalupload.Options{Sink: s})
	post(t, srv, key, entries(1, 10))
	// A snapshot from before line 8 was restored, and the machine went on from there: its
	// seqnums are lower than the furthest one stored, its times later.
	back := strings.ReplaceAll(entriesOf("5e1d", "pod1.example.test", "cc", 8, 9), "line", "after the revert, line")
	back = strings.ReplaceAll(back, "t=", "t=f")
	post(t, srv, key, back)
	post(t, srv, key, back) // and its resend is dropped
	want := "line 1|line 2|line 3|line 4|line 5|line 6|line 7|line 8|line 9|line 10|after the revert, line 8|after the revert, line 9"
	if got := strings.Join(s.messages(), "|"); got != want {
		t.Errorf("stored %s", got)
	}
}
