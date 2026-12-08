package otlplogs

import (
	"compress/gzip"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// Limits on one request. The decoded limit stops a small gzip body from growing without end.
const (
	DefaultMaxBody    = 4 << 20
	DefaultMaxDecoded = 16 << 20
)

// Sink takes batches of Log Lines. *logstore.Queue implements it.
type Sink interface {
	Append(source string, lines []logstore.LogLine) error
}

// Handler serves /otlp/v1/logs. It needs the Kind's running Sources, which hold the keys.
func (k *Kind) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /otlp/v1/logs", k.serveLogs)
	for _, signal := range []string{"traces", "metrics"} {
		mux.HandleFunc("/otlp/v1/"+signal, func(w http.ResponseWriter, r *http.Request) {
			msg := "Flowmon takes logs only. Send to /otlp/v1/logs, and for Stalwart set enableSpanExporter: false on the tracer."
			writeStatus(w, r, http.StatusNotFound, msg)
		})
	}
	return mux
}

// contentKind is how a request's body is encoded.
type contentKind int

const (
	protobuf contentKind = iota
	jsonBody
)

func (k *Kind) serveLogs(w http.ResponseWriter, r *http.Request) {
	enc := encodingOf(r)
	src, ok := k.authenticate(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="flowmon"`)
		writeStatus(w, r, http.StatusUnauthorized, "missing or wrong key: send the Data Source's key as a Bearer token")
		return
	}
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var kind contentKind
	switch ct {
	case "application/x-protobuf", "application/protobuf":
		kind = protobuf
	case "application/json":
		kind = jsonBody
	default:
		writeStatus(w, r, http.StatusUnsupportedMediaType, "Content-Type must be application/x-protobuf or application/json")
		return
	}
	var body io.Reader = http.MaxBytesReader(w, r.Body, k.opts.MaxBody)
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			writeBodyError(w, r, err)
			return
		}
		defer zr.Close()
		body = zr
	default:
		writeStatus(w, r, http.StatusUnsupportedMediaType, "Content-Encoding must be gzip or none")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(body, k.opts.MaxDecoded+1))
	switch {
	case err != nil:
		writeBodyError(w, r, err)
		return
	case int64(len(raw)) > k.opts.MaxDecoded:
		writeStatus(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("the request is larger than %d bytes once decompressed", k.opts.MaxDecoded))
		return
	}
	d, err := decode(kind, raw)
	if err != nil {
		writeStatus(w, r, http.StatusBadRequest, err.Error())
		return
	}
	res := mapLogs(d, senderAddr(r))
	if err := k.append(src.id, res.Lines); err != nil {
		var full *logstore.FullError
		switch {
		case errors.As(err, &full):
			secs := max(1, int(math.Ceil(full.RetryAfter.Seconds())))
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			msg := "Flowmon's log queue is full; retry later"
			if errors.Is(err, logstore.ErrUnavailable) {
				msg = "Flowmon's Log Store is unavailable; keep the logs and retry later"
			}
			writeStatus(w, r, http.StatusServiceUnavailable, msg)
		case errors.Is(err, logstore.ErrTooLarge):
			writeStatus(w, r, http.StatusRequestEntityTooLarge, "the request holds more lines than the log queue can ever hold; send smaller batches")
		case errors.Is(err, logstore.ErrClosed):
			w.Header().Set("Retry-After", "5")
			writeStatus(w, r, http.StatusServiceUnavailable, "Flowmon is shutting down")
		default:
			k.opts.Logger.Error("queuing OTLP logs", "source", src.id, "err", err)
			writeStatus(w, r, http.StatusInternalServerError, "could not queue the logs")
		}
		return
	}
	if len(res.Lines) > 0 {
		src.received(len(res.Lines), k.opts.Now())
	}
	writeSuccess(w, enc, res.Rejected)
}

// append queues a request's lines; a request with none has nothing to queue.
func (k *Kind) append(source string, lines []logstore.LogLine) error {
	if len(lines) == 0 {
		return nil
	}
	return k.opts.Sink.Append(source, lines)
}

func decode(kind contentKind, raw []byte) (*logspb.LogsData, error) {
	if kind == jsonBody {
		return decodeJSON(raw)
	}
	return decodeProtobuf(raw)
}

// encodingOf is the response's encoding: the request's, so an error is readable.
func encodingOf(r *http.Request) contentKind {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct == "application/json" {
		return jsonBody
	}
	return protobuf
}

// authenticate finds the running Source whose key is the request's Bearer token. It
// compares against every key, so the time taken doesn't say which prefix matched.
func (k *Kind) authenticate(r *http.Request) (*running, bool) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "bearer") || token == "" {
		return nil, false
	}
	sum := sha256.Sum256([]byte(token))
	k.mu.Lock()
	defer k.mu.Unlock()
	var found *running
	for _, run := range k.running {
		if subtle.ConstantTimeCompare(sum[:], run.keySum[:]) == 1 {
			found = run
		}
	}
	return found, found != nil
}

// senderAddr is the peer's address without the port. A proxy in front shows as the sender.
func senderAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeBodyError(w http.ResponseWriter, r *http.Request, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeStatus(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("the request is larger than %d bytes", tooBig.Limit))
		return
	}
	writeStatus(w, r, http.StatusBadRequest, "can't read the request body: "+err.Error())
}

// grpcCode is the google.rpc.Code an HTTP status stands for.
func grpcCode(status int) int {
	switch status {
	case http.StatusUnauthorized:
		return 16
	case http.StatusNotFound:
		return 5
	case http.StatusTooManyRequests:
		return 8
	case http.StatusServiceUnavailable:
		return 14
	case http.StatusInternalServerError:
		return 13
	}
	return 3
}

// writeStatus answers an error as the OTLP/HTTP spec says: a google.rpc.Status in the
// request's encoding.
func writeStatus(w http.ResponseWriter, r *http.Request, status int, msg string) {
	code := grpcCode(status)
	if encodingOf(r) == jsonBody {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"code":%d,"message":%s}`, code, strconv.Quote(msg))
		return
	}
	var b []byte
	b = protowire.AppendTag(b, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(code))
	b = protowire.AppendTag(b, 2, protowire.BytesType)
	b = protowire.AppendString(b, msg)
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// writeSuccess answers 200 with an ExportLogsServiceResponse. With rejected records it
// carries a partial_success, which tells the sender not to retry them.
func writeSuccess(w http.ResponseWriter, enc contentKind, rejected int64) {
	const rejectedMsg = "records with neither a body nor an attribute were not stored"
	if enc == jsonBody {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if rejected == 0 {
			_, _ = w.Write([]byte("{}"))
			return
		}
		fmt.Fprintf(w, `{"partialSuccess":{"rejectedLogRecords":"%d","errorMessage":%s}}`, rejected, strconv.Quote(rejectedMsg))
		return
	}
	var b []byte
	if rejected > 0 {
		var ps []byte
		ps = protowire.AppendTag(ps, 1, protowire.VarintType)
		ps = protowire.AppendVarint(ps, uint64(rejected))
		ps = protowire.AppendTag(ps, 2, protowire.BytesType)
		ps = protowire.AppendString(ps, rejectedMsg)
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendBytes(b, ps)
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}
