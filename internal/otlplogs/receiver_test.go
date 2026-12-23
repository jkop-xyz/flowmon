package otlplogs_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/proto"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
	"github.com/jkop-xyz/flowmon/internal/otlplogs"
)

const key = "flm_test-key"

type sink struct {
	mu    sync.Mutex
	got   map[string][]logstore.LogLine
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
	if s.got == nil {
		s.got = map[string][]logstore.LogLine{}
	}
	s.got[source] = append(s.got[source], lines...)
	return nil
}

type reporter struct {
	mu      sync.Mutex
	details []string
	failed  error
}

func (r *reporter) Succeeded(d string) { r.mu.Lock(); r.details = append(r.details, d); r.mu.Unlock() }
func (r *reporter) Failed(err error)   { r.mu.Lock(); r.failed = err; r.mu.Unlock() }
func (r *reporter) Warn([]string)      {}
func (r *reporter) Received(n int)     { r.Succeeded(fmt.Sprintf("%d lines in the last minute", n)) }

// start runs one Source with the key and returns the receiver's server and a stop func.
func start(t *testing.T, s otlplogs.Sink, opts otlplogs.Options) (*httptest.Server, *reporter, context.CancelFunc) {
	t.Helper()
	return startWith(t, s, opts, datasource.Settings{"key": key})
}

func startWith(t *testing.T, s otlplogs.Sink, opts otlplogs.Options, settings datasource.Settings) (*httptest.Server, *reporter, context.CancelFunc) {
	t.Helper()
	opts.Sink = s
	opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	k := otlplogs.New(opts)
	rep := &reporter{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		k.Run(ctx, datasource.Source{ID: "src1", Settings: settings}, rep)
		close(done)
	}()
	srv := httptest.NewServer(k.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(func() { cancel(); <-done })
	// Run registers the key asynchronously.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if post(t, srv, "application/json", nil, []byte(`{}`), key).StatusCode == http.StatusOK {
			return srv, rep, cancel
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the Source never started")
	return nil, nil, nil
}

func post(t *testing.T, srv *httptest.Server, ct string, hdr map[string]string, body []byte, bearer string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/otlp/v1/logs", bytes.NewReader(body))
	req.Header.Set("Content-Type", ct)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func str(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func request(records ...*logspb.LogRecord) *logspb.LogsData {
	return &logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("service.name", "stalwart"), str("host.name", "mail1"), str("deployment", "prod")}},
		ScopeLogs: []*logspb.ScopeLogs{{
			Scope:      &commonpb.InstrumentationScope{Name: "stalwart", Attributes: []*commonpb.KeyValue{str("deployment", "scope-wins-over-resource")}},
			LogRecords: records,
		}},
	}}}
}

var sentAt = time.Date(2026, 12, 8, 10, 30, 0, 123456000, time.UTC)

func authFailed() *logspb.LogRecord {
	return &logspb.LogRecord{
		TimeUnixNano:   uint64(sentAt.UnixNano()),
		SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_INFO,
		Body:           &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "Authentication failed"}},
		TraceId:        []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanId:         []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00, 0x11},
		Attributes: []*commonpb.KeyValue{str("remoteIp", "192.0.2.7"), str("event", "auth.failed"),
			{Key: "remotePort", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 51234}}}},
	}
}

func checkAuthFailed(t *testing.T, l logstore.LogLine) {
	t.Helper()
	if !l.Time.Equal(sentAt) || l.App != "stalwart" || l.Host != "mail1" || l.Severity != logstore.Info || l.Message != "Authentication failed" {
		t.Errorf("line = %+v", l)
	}
	if l.TraceID != "0102030405060708090a0b0c0d0e0f10" || l.SpanID != "aabbccddeeff0011" {
		t.Errorf("ids = %q %q", l.TraceID, l.SpanID)
	}
	want := map[string]string{"remoteIp": "192.0.2.7", "event": "auth.failed", "remotePort": "51234", "deployment": "scope-wins-over-resource"}
	for k, v := range want {
		if l.Fields[k] != v {
			t.Errorf("field %s = %q, want %q (fields %v)", k, l.Fields[k], v, l.Fields)
		}
	}
	if _, dup := l.Fields["service.name"]; dup {
		t.Errorf("service.name should be the App, not a field: %v", l.Fields)
	}
	if l.Sender != "127.0.0.1" {
		t.Errorf("sender = %q", l.Sender)
	}
}

// The sender may be a proxy or a gateway, so it isn't taken for the host.
func TestALineWithoutAHostGetsTheOneSetOnTheSource(t *testing.T) {
	for _, tc := range []struct{ set, sent, want string }{
		{"", "", ""},
		{" mail1 ", "", "mail1"},
		{"mail1", "mail2", "mail2"},
	} {
		s := &sink{}
		srv, _, _ := startWith(t, s, otlplogs.Options{}, datasource.Settings{"key": key, "host": tc.set})
		d := request(authFailed())
		d.ResourceLogs[0].Resource.Attributes = []*commonpb.KeyValue{str("service.name", "stalwart"), str("host.name", tc.sent)}
		body, _ := proto.Marshal(d)
		if resp := post(t, srv, "application/x-protobuf", nil, body, key); resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode)
		}
		if got := s.got["src1"][0].Host; got != tc.want {
			t.Errorf("set %q, sent %q: host %q, want %q", tc.set, tc.sent, got, tc.want)
		}
	}
}

func TestProtobuf(t *testing.T) {
	s := &sink{}
	srv, rep, _ := start(t, s, otlplogs.Options{})
	body, _ := proto.Marshal(request(authFailed()))
	resp := post(t, srv, "application/x-protobuf", nil, body, key)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/x-protobuf" {
		t.Fatalf("%d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if b, _ := io.ReadAll(resp.Body); len(b) != 0 {
		t.Errorf("a full success carries no partial success: %x", b)
	}
	if len(s.got["src1"]) != 1 {
		t.Fatalf("got %v", s.got)
	}
	checkAuthFailed(t, s.got["src1"][0])
	if len(rep.details) == 0 || !strings.Contains(rep.details[len(rep.details)-1], "1 lines in the last minute") {
		t.Errorf("health = %v", rep.details)
	}
}

func TestJSON(t *testing.T) {
	// The OTLP/HTTP JSON mapping: hex IDs, camelCase, 64-bit ints as strings, enums as numbers.
	body := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"stalwart"}},{"key":"host.name","value":{"stringValue":"mail1"}},{"key":"deployment","value":{"stringValue":"prod"}}]},
	"scopeLogs":[{"scope":{"name":"stalwart","attributes":[{"key":"deployment","value":{"stringValue":"scope-wins-over-resource"}}]},
	"logRecords":[{"timeUnixNano":"1796725800123456000","severityNumber":9,"body":{"stringValue":"Authentication failed"},
	"traceId":"0102030405060708090A0B0C0D0E0F10","spanId":"aabbccddeeff0011",
	"attributes":[{"key":"remoteIp","value":{"stringValue":"192.0.2.7"}},{"key":"event","value":{"stringValue":"auth.failed"}},{"key":"remotePort","value":{"intValue":"51234"}}]}]}]}]}`
	if got := time.Unix(0, 1796725800123456000).UTC(); !got.Equal(sentAt) {
		t.Fatalf("test time is %v", got)
	}
	s := &sink{}
	srv, _, _ := start(t, s, otlplogs.Options{})
	resp := post(t, srv, "application/json", nil, []byte(body), key)
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(b) != "{}" {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	checkAuthFailed(t, s.got["src1"][0])

	resp = post(t, srv, "application/json", nil, []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"traceId":"zz","body":{"stringValue":"x"}}]}]}]}`), key)
	if resp.StatusCode != 400 {
		t.Errorf("a trace ID that isn't hex: %d", resp.StatusCode)
	}
	resp = post(t, srv, "application/json", nil, []byte(`not json`), key)
	if resp.StatusCode != 400 {
		t.Errorf("not JSON: %d", resp.StatusCode)
	}
}

func gz(t *testing.T, b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

func TestGzip(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, s, otlplogs.Options{})
	body, _ := proto.Marshal(request(authFailed()))
	resp := post(t, srv, "application/x-protobuf", map[string]string{"Content-Encoding": "gzip"}, gz(t, body), key)
	if resp.StatusCode != 200 || len(s.got["src1"]) != 1 {
		t.Fatalf("%d %v", resp.StatusCode, s.got)
	}
	checkAuthFailed(t, s.got["src1"][0])
	resp = post(t, srv, "application/x-protobuf", map[string]string{"Content-Encoding": "gzip"}, body, key)
	if resp.StatusCode != 400 {
		t.Errorf("claims gzip, isn't: %d", resp.StatusCode)
	}
	resp = post(t, srv, "application/x-protobuf", map[string]string{"Content-Encoding": "br"}, body, key)
	if resp.StatusCode != 415 {
		t.Errorf("brotli: %d", resp.StatusCode)
	}
}

func TestWrongKey(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, s, otlplogs.Options{})
	body, _ := proto.Marshal(request(authFailed()))
	for name, bearer := range map[string]string{"none": "", "wrong": "flm_other", "prefix": key[:len(key)-1], "longer": key + "x"} {
		resp := post(t, srv, "application/x-protobuf", nil, body, bearer)
		if resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	if len(s.got) != 0 {
		t.Errorf("stored %v", s.got)
	}
}

func TestKeyStopsWorkingWhenTheSourceStops(t *testing.T) {
	s := &sink{}
	srv, _, stop := start(t, s, otlplogs.Options{})
	stop()
	body, _ := proto.Marshal(request(authFailed()))
	deadline := time.Now().Add(2 * time.Second)
	for {
		if post(t, srv, "application/x-protobuf", nil, body, key).StatusCode == 401 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the key still works after the Source stopped")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTooLarge(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, s, otlplogs.Options{MaxBody: 1000, MaxDecoded: 5000})
	resp := post(t, srv, "application/x-protobuf", nil, bytes.Repeat([]byte{0}, 1001), key)
	if resp.StatusCode != 413 {
		t.Errorf("oversized body: %d", resp.StatusCode)
	}
	// Small on the wire, large once decompressed.
	resp = post(t, srv, "application/x-protobuf", map[string]string{"Content-Encoding": "gzip"}, gz(t, bytes.Repeat([]byte{0}, 100_000)), key)
	if resp.StatusCode != 413 {
		t.Errorf("gzip bomb: %d", resp.StatusCode)
	}
	if s.calls != 0 {
		t.Errorf("queued %d batches", s.calls)
	}
}

func TestFullQueue(t *testing.T) {
	s := &sink{err: &logstore.FullError{RetryAfter: 1500 * time.Millisecond}}
	srv, _, _ := start(t, s, otlplogs.Options{})
	body, _ := proto.Marshal(request(authFailed()))
	resp := post(t, srv, "application/x-protobuf", nil, body, key)
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "2" {
		t.Errorf("%d Retry-After %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	s.err = logstore.ErrTooLarge
	if resp := post(t, srv, "application/x-protobuf", nil, body, key); resp.StatusCode != 413 {
		t.Errorf("a batch larger than the queue: %d", resp.StatusCode)
	}
	s.err = errors.New("disk")
	if resp := post(t, srv, "application/x-protobuf", nil, body, key); resp.StatusCode != 500 {
		t.Errorf("a queue failure: %d", resp.StatusCode)
	}
	// A request with no lines has nothing to queue, so a full queue doesn't matter to it.
	s.err = &logstore.FullError{RetryAfter: time.Second}
	if resp := post(t, srv, "application/json", nil, []byte(`{"resourceLogs":[]}`), key); resp.StatusCode != 200 {
		t.Errorf("empty request: %d", resp.StatusCode)
	}
}

func TestPartialSuccess(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, s, otlplogs.Options{})
	empty := &logspb.LogRecord{TimeUnixNano: 1}
	body, _ := proto.Marshal(request(authFailed(), empty, empty))
	resp := post(t, srv, "application/x-protobuf", nil, body, key)
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || len(b) == 0 || len(s.got["src1"]) != 1 {
		t.Fatalf("%d %x %v", resp.StatusCode, b, s.got)
	}
	// ExportLogsServiceResponse{partial_success{rejected_log_records: 2, error_message}}
	if b[0] != 0x0a || b[2] != 0x08 || b[3] != 2 {
		t.Errorf("response = %x", b)
	}
	resp = post(t, srv, "application/json", nil, []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"timeUnixNano":"1"}]}]}]}`), key)
	b, _ = io.ReadAll(resp.Body)
	if !strings.Contains(string(b), `"rejectedLogRecords":"1"`) {
		t.Errorf("json response = %s", b)
	}
}

func TestSeverityAndBodyFallbacks(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, s, otlplogs.Options{})
	arr := &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{
		{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}}}}}}
	body, _ := proto.Marshal(request(
		&logspb.LogRecord{SeverityText: "WARN", EventName: "auth.failed", Attributes: []*commonpb.KeyValue{{Key: "list", Value: arr}}},
		&logspb.LogRecord{SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_FATAL, ObservedTimeUnixNano: uint64(sentAt.UnixNano()), Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "boom"}}},
	))
	if resp := post(t, srv, "application/x-protobuf", nil, body, key); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	a, b := s.got["src1"][0], s.got["src1"][1]
	if a.Severity != logstore.Warning || a.Message != "auth.failed" || !a.Time.IsZero() || !strings.Contains(a.Fields["list"], "true") {
		t.Errorf("a = %+v", a)
	}
	if b.Severity != logstore.Critical || !b.Time.Equal(sentAt) {
		t.Errorf("b = %+v", b)
	}
}

func TestTracesAreNotTaken(t *testing.T) {
	srv, _, _ := start(t, &sink{}, otlplogs.Options{})
	for _, p := range []string{"/otlp/v1/traces", "/otlp/v1/metrics"} {
		resp, err := http.Post(srv.URL+p, "application/x-protobuf", strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 404 || !strings.Contains(string(b), "enableSpanExporter: false") {
			t.Errorf("%s: %d %q", p, resp.StatusCode, b)
		}
	}
	resp, _ := http.Get(srv.URL + "/otlp/v1/logs")
	if resp.StatusCode != 405 {
		t.Errorf("GET: %d", resp.StatusCode)
	}
}

func TestWrongContentType(t *testing.T) {
	srv, _, _ := start(t, &sink{}, otlplogs.Options{})
	if resp := post(t, srv, "text/plain", nil, []byte("x"), key); resp.StatusCode != 415 {
		t.Errorf("%d", resp.StatusCode)
	}
}

// What a sender sends reaches the Log Store, with the old-clock rule applied.
func TestEndToEndIntoTheLogStore(t *testing.T) {
	ctx := context.Background()
	eng, err := logduckdb.Open(ctx, t.TempDir()+"/logs.duckdb", logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	q := logstore.NewQueue(eng, logstore.QueueOptions{Now: func() time.Time { return now }, RetentionDays: func(string) int { return 30 },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer q.Close(ctx)
	srv, _, _ := start(t, q, otlplogs.Options{})

	old := authFailed()
	old.TimeUnixNano = 0 // 1970, a sender whose clock never got set
	old.ObservedTimeUnixNano = 1
	body, _ := proto.Marshal(request(authFailed(), old))
	if resp := post(t, srv, "application/x-protobuf", map[string]string{"Content-Encoding": "gzip"}, gz(t, body), key); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	if err := q.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := eng.Search(ctx, logstore.Filter{Sources: []string{"src1"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Lines) != 2 {
		t.Fatalf("stored %d lines", len(page.Lines))
	}
	// The 1970 line is filed under today, not under a day of its own.
	if days, _ := eng.Days(ctx); len(days) != 1 {
		t.Errorf("days = %v", days)
	}
	for _, l := range page.Lines {
		switch {
		case l.Fields[logstore.SenderTimeField] != "":
			if !l.Time.Equal(now) || l.Fields[logstore.SenderTimeField] != "1970-01-01T00:00:00.000000001Z" {
				t.Errorf("old line = %+v", l)
			}
		default:
			checkAuthFailed(t, l)
		}
	}
	// A session's lines are found by span.
	if lines, _ := eng.Session(ctx, "aabbccddeeff0011"); len(lines) != 2 {
		t.Errorf("session = %d lines", len(lines))
	}
}

// With the Log Store unavailable, the receiver must not say "received": the sender keeps
// its lines and retries, and the lines count as refused.
func TestUnavailableLogStoreAnswers503AndKeepsTheLines(t *testing.T) {
	ctx := context.Background()
	q := logstore.NewQueue(logstore.Unavailable(errors.New("permission denied")), logstore.QueueOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer q.Close(ctx)
	srv, _, _ := start(t, q, otlplogs.Options{})
	body, _ := proto.Marshal(request(authFailed()))
	resp := post(t, srv, "application/x-protobuf", nil, body, key)
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("%d Retry-After %q, want 503 with a Retry-After", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if c := q.Counts()["src1"]; c.Accepted != 0 || c.Refused != 1 {
		t.Errorf("counts %+v, want 0 accepted and 1 refused", c)
	}
}

func TestKeysInLinesAreRedacted(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, logreceive.RedactingSink(s), otlplogs.Options{})
	rec := authFailed()
	rec.Body = &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "retry with Authorization: Bearer flm_Secret-Key_123_abcdefghijklmnopqrst"}}
	rec.Attributes = append(rec.Attributes, str("cmdline", "curl -H 'Authorization: Bearer flm_Secret-Key_123_abcdefghijklmnopqrst'"))
	body, _ := proto.Marshal(request(rec))
	if resp := post(t, srv, "application/x-protobuf", nil, body, key); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	l := s.got["src1"][0]
	if strings.Contains(l.Message, "Secret") || strings.Contains(l.Fields["cmdline"], "Secret") {
		t.Errorf("a key reached the sink: %q %q", l.Message, l.Fields["cmdline"])
	}
}

func TestKeysInBytesAttributesAreRedacted(t *testing.T) {
	s := &sink{}
	srv, _, _ := start(t, s, otlplogs.Options{})
	secret := "flm_Secret-Key_123_abcdefghijklmnopqrst"
	rec := authFailed()
	rec.Attributes = append(rec.Attributes,
		&commonpb.KeyValue{Key: "blob", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte("url " + secret)}}},
		&commonpb.KeyValue{Key: "list", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{
			{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte("again " + secret)}}}}}}})
	body, _ := proto.Marshal(request(rec))
	if resp := post(t, srv, "application/x-protobuf", nil, body, key); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	l := s.got["src1"][0]
	raw, err := base64.StdEncoding.DecodeString(l.Fields["blob"])
	if err != nil || strings.Contains(string(raw), "Secret") || !strings.Contains(string(raw), "flm_[redacted]") {
		t.Errorf("blob = %q, %v", raw, err)
	}
	var parsed struct {
		ArrayValue struct {
			Values []struct {
				BytesValue string `json:"bytesValue"`
			} `json:"values"`
		} `json:"arrayValue"`
	}
	if err := json.Unmarshal([]byte(l.Fields["list"]), &parsed); err != nil || len(parsed.ArrayValue.Values) != 1 {
		t.Fatalf("list = %q, %v", l.Fields["list"], err)
	}
	inner, _ := base64.StdEncoding.DecodeString(parsed.ArrayValue.Values[0].BytesValue)
	if strings.Contains(string(inner), "Secret") || !strings.Contains(string(inner), "flm_[redacted]") {
		t.Errorf("inner = %q", inner)
	}
}
