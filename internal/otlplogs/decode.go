package otlplogs

import (
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// The OTLP logs request is wire-compatible with logs/v1's LogsData (both are one repeated
// ResourceLogs at field 1), so decoding into it avoids linking the gRPC service package.

// decodeProtobuf reads an ExportLogsServiceRequest in protobuf.
func decodeProtobuf(body []byte) (*logspb.LogsData, error) {
	var d logspb.LogsData
	if err := proto.Unmarshal(body, &d); err != nil {
		return nil, fmt.Errorf("not an OTLP protobuf logs request: %w", err)
	}
	return &d, nil
}

// decodeJSON reads an ExportLogsServiceRequest in the OTLP/HTTP JSON mapping. That mapping
// is protobuf's JSON mapping except that trace and span IDs are hex, not base64, so those
// are converted before protojson reads the rest.
func decodeJSON(body []byte) (*logspb.LogsData, error) {
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("not JSON: %w", err)
	}
	if err := idsToBase64(doc); err != nil {
		return nil, err
	}
	fixed, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var d logspb.LogsData
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(fixed, &d); err != nil {
		return nil, fmt.Errorf("not an OTLP JSON logs request: %w", err)
	}
	return &d, nil
}

func idsToBase64(doc map[string]any) error {
	for _, rl := range list(doc["resourceLogs"]) {
		for _, sl := range list(rl["scopeLogs"]) {
			for _, rec := range list(sl["logRecords"]) {
				for _, key := range []string{"traceId", "spanId"} {
					s, ok := rec[key].(string)
					if !ok {
						continue
					}
					b, err := hex.DecodeString(s)
					if err != nil {
						return fmt.Errorf("%s %q is not hex", key, s)
					}
					rec[key] = base64.StdEncoding.EncodeToString(b)
				}
			}
		}
	}
	return nil
}

// list returns the objects in a JSON array, skipping anything else.
func list(v any) []map[string]any {
	var out []map[string]any
	arr, _ := v.([]any)
	for _, e := range arr {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// Resource and record attributes that fill Log Line columns rather than fields.
const (
	attrService   = "service.name"
	attrHost      = "host.name"
	attrContainer = "container.name"
	attrUnit      = "systemd.unit"
)

// mapResult is what one request turned into.
type mapResult struct {
	Lines []logstore.LogLine
	// Rejected counts records that carry nothing to store.
	Rejected int64
}

// mapLogs turns a request into Log Lines. Resource, scope and record attributes become
// fields, a record's own winning over its scope's and resource's. A record with neither
// a body nor an attribute is rejected. A resource without a host.name gets host: the sender
// can't stand in for it, as it may be a proxy or a gateway.
func mapLogs(d *logspb.LogsData, sender, host string) mapResult {
	var out mapResult
	for _, rl := range d.GetResourceLogs() {
		res := attrs(rl.GetResource().GetAttributes())
		app, own, container, unit := take(res, attrService), take(res, attrHost), take(res, attrContainer), take(res, attrUnit)
		for _, sl := range rl.GetScopeLogs() {
			scope := attrs(sl.GetScope().GetAttributes())
			for _, rec := range sl.GetLogRecords() {
				if rec.GetBody() == nil && len(rec.GetAttributes()) == 0 {
					out.Rejected++
					continue
				}
				fields := make(map[string]string, len(res)+len(scope)+len(rec.GetAttributes()))
				for _, m := range []map[string]string{res, scope, attrs(rec.GetAttributes())} {
					for k, v := range m {
						fields[k] = v
					}
				}
				l := logstore.LogLine{
					Time:      recordTime(rec),
					Sender:    sender,
					Host:      cmp.Or(own, host),
					App:       app,
					Unit:      unit,
					Container: container,
					Severity:  severity(rec),
					Message:   value(rec.GetBody()),
					TraceID:   id(rec.GetTraceId()),
					SpanID:    id(rec.GetSpanId()),
				}
				if l.Message == "" {
					l.Message = rec.GetEventName()
				}
				if len(fields) > 0 {
					l.Fields = fields
				}
				out.Lines = append(out.Lines, l)
			}
		}
	}
	return out
}

func take(m map[string]string, key string) string {
	v := m[key]
	delete(m, key)
	return v
}

func attrs(kvs []*commonpb.KeyValue) map[string]string {
	m := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		m[kv.GetKey()] = value(kv.GetValue())
	}
	return m
}

// value renders an AnyValue as text: scalars as themselves, arrays and maps as JSON.
func value(v *commonpb.AnyValue) string {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(logreceive.RedactBytes(x.BytesValue))
	case *commonpb.AnyValue_ArrayValue, *commonpb.AnyValue_KvlistValue:
		// JSON carries bytes as base64, so keys are taken out of them before.
		c := proto.Clone(v).(*commonpb.AnyValue)
		redactBytesIn(c)
		b, _ := protojson.Marshal(c)
		return string(b)
	}
	return ""
}

// redactBytesIn takes keys out of every bytes value inside v.
func redactBytesIn(v *commonpb.AnyValue) {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_BytesValue:
		x.BytesValue = logreceive.RedactBytes(x.BytesValue)
	case *commonpb.AnyValue_ArrayValue:
		for _, e := range x.ArrayValue.GetValues() {
			redactBytesIn(e)
		}
	case *commonpb.AnyValue_KvlistValue:
		for _, kv := range x.KvlistValue.GetValues() {
			redactBytesIn(kv.GetValue())
		}
	}
}

// recordTime is the sender's time for the record: its own time, else when the sender
// observed it. Zero means neither was given.
func recordTime(r *logspb.LogRecord) time.Time {
	for _, ns := range []uint64{r.GetTimeUnixNano(), r.GetObservedTimeUnixNano()} {
		if ns != 0 {
			return time.Unix(0, int64(ns)).UTC()
		}
	}
	return time.Time{}
}

// severity prefers the number; a sender that gives only the text gets it read by name.
func severity(r *logspb.LogRecord) logstore.Severity {
	if n := r.GetSeverityNumber(); n != 0 {
		return logstore.SeverityFromOTel(int32(n))
	}
	switch strings.ToLower(r.GetSeverityText()) {
	case "trace", "debug":
		return logstore.Debug
	case "notice":
		return logstore.Notice
	case "warn", "warning":
		return logstore.Warning
	case "error", "err":
		return logstore.Error
	case "fatal", "critical", "crit":
		return logstore.Critical
	case "alert":
		return logstore.Alert
	case "emergency", "emerg":
		return logstore.Emergency
	}
	return logstore.Info
}

// id is a trace or span ID as lower-case hex; all zeros means none.
func id(b []byte) string {
	for _, c := range b {
		if c != 0 {
			return hex.EncodeToString(b)
		}
	}
	return ""
}
