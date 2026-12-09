package syslogrecv

import (
	"bufio"
	"encoding/json"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	testSender = netip.MustParseAddr("192.0.2.1")
	testNow    = time.Date(2025, 12, 9, 10, 20, 0, 0, time.UTC)
)

type expectation struct {
	Time      string            `json:"time"`
	Host      string            `json:"host"`
	App       string            `json:"app"`
	Container string            `json:"container"`
	Severity  string            `json:"severity"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields"`
}

// TestVendorSamples reads every testdata/*.txt: "> raw line", then "= expected Log Line".
func TestVendorSamples(t *testing.T) {
	files, err := filepath.Glob("testdata/*.txt")
	if err != nil || len(files) < 7 {
		t.Fatalf("samples: %v, %d files", err, len(files))
	}
	for _, name := range files {
		t.Run(strings.TrimSuffix(filepath.Base(name), ".txt"), func(t *testing.T) {
			f, err := os.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			sc := bufio.NewScanner(f)
			sc.Buffer(nil, 1<<20)
			var raw string
			samples := 0
			for sc.Scan() {
				switch text := sc.Text(); {
				case strings.HasPrefix(text, "> "):
					raw = strings.TrimPrefix(text, "> ")
				case strings.HasPrefix(text, "= "):
					var want expectation
					if err := json.Unmarshal([]byte(strings.TrimPrefix(text, "= ")), &want); err != nil {
						t.Fatalf("%q: bad expectation: %v", raw, err)
					}
					checkSample(t, raw, want)
					samples++
				}
			}
			if samples == 0 {
				t.Fatal("no samples")
			}
		})
	}
}

func checkSample(t *testing.T, raw string, want expectation) {
	t.Helper()
	got, ok := Parse([]byte(raw), ParseContext{Sender: testSender, Now: testNow})
	if !ok {
		t.Errorf("%q: not parsed", raw)
		return
	}
	var wantTime time.Time
	if want.Time != "" {
		var err error
		if wantTime, err = time.Parse(time.RFC3339Nano, want.Time); err != nil {
			t.Fatalf("%q: bad time %q", raw, want.Time)
		}
	}
	switch {
	case !got.Time.Equal(wantTime):
		t.Errorf("%q: time = %v, want %v", raw, got.Time, wantTime)
	case got.Host != want.Host, got.App != want.App, got.Container != want.Container:
		t.Errorf("%q: host/app/container = %q/%q/%q, want %q/%q/%q", raw, got.Host, got.App, got.Container, want.Host, want.App, want.Container)
	case got.Severity.String() != want.Severity:
		t.Errorf("%q: severity = %s, want %s", raw, got.Severity, want.Severity)
	case got.Message != want.Message:
		t.Errorf("%q: message = %q, want %q", raw, got.Message, want.Message)
	case got.Sender != testSender.String():
		t.Errorf("%q: sender = %q", raw, got.Sender)
	case !maps.Equal(got.Fields, nilIfEmpty(want.Fields)):
		t.Errorf("%q: fields = %v, want %v", raw, got.Fields, want.Fields)
	}
}

func nilIfEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func TestParseYearRollsBack(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)
	l, _ := Parse([]byte("<13>Dec 31 23:59:59 host app: x"), ParseContext{Sender: testSender, Now: now})
	if want := time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC); !l.Time.Equal(want) {
		t.Errorf("time = %v, want %v", l.Time, want)
	}
}

func TestParseZone(t *testing.T) {
	zone := time.FixedZone("UTC+10", 10*3600)
	l, _ := Parse([]byte("<13>Dec  9 20:15:01 host app: x"), ParseContext{Sender: testSender, Now: testNow, Zone: zone})
	if want := time.Date(2025, 12, 9, 10, 15, 1, 0, time.UTC); !l.Time.Equal(want) {
		t.Errorf("time = %v, want %v", l.Time, want)
	}
}

func TestParseBlankAndBinary(t *testing.T) {
	if _, ok := Parse([]byte(" \r\n"), ParseContext{Sender: testSender, Now: testNow}); ok {
		t.Error("a blank line was kept")
	}
	l, ok := Parse([]byte("<14>app: bad \xff\xfe bytes\x00"), ParseContext{Sender: testSender, Now: testNow})
	if !ok || l.App != "app" || !strings.Contains(l.Message, "�") || strings.ContainsRune(l.Message, 0) {
		t.Errorf("got %+v", l)
	}
}

func TestStructuredDataIsCapped(t *testing.T) {
	var sd strings.Builder
	sd.WriteString("[big@1")
	for i := range 7705 {
		sd.WriteString(" p" + strconv.Itoa(i) + `="v"`)
	}
	sd.WriteString(`][long@1 ` + strings.Repeat("n", 300) + `="` + strings.Repeat("x", 5000) + `"] the message`)
	l, ok := Parse([]byte("<14>1 2025-12-09T10:00:00Z host app 1 - "+sd.String()), ParseContext{Sender: testSender, Now: testNow})
	if !ok || l.Message != "the message" {
		t.Fatalf("ok=%v message=%q", ok, l.Message)
	}
	// 64 parameters, plus facility, pid and the cut note.
	if len(l.Fields) > MaxFields+3 {
		t.Errorf("%d fields", len(l.Fields))
	}
	if cut := l.Fields[FieldCut]; !strings.Contains(cut, "7642 structured data parameters over the limit") {
		t.Errorf("cut = %q", cut)
	}
	for k, v := range l.Fields {
		if len(k) > MaxFieldName || len(v) > MaxFieldValue {
			t.Errorf("field %q is %d+%d bytes", k[:10], len(k), len(v))
		}
	}
}

func TestNULsAreRemoved(t *testing.T) {
	l, _ := Parse([]byte("<14>app: a\x00b\x00"), ParseContext{Sender: testSender, Now: testNow})
	if l.Message != "ab" {
		t.Errorf("message = %q", l.Message)
	}
}
