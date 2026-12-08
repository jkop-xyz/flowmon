package journalupload

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// binaryField is a field in the export format's binary form.
func binaryField(name string, value []byte) string {
	var n [8]byte
	binary.LittleEndian.PutUint64(n[:], uint64(len(value)))
	return name + "\n" + string(n[:]) + string(value) + "\n"
}

func parseAll(t *testing.T, in string, l Limits) ([]*Entry, error) {
	t.Helper()
	p := NewParser(iotest.OneByteReader(strings.NewReader(in)), l) // as small chunks as a chunked upload can arrive in
	var out []*Entry
	for {
		e, err := p.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, e)
	}
}

func value(e *Entry, name string) string {
	for _, f := range e.Fields {
		if f.Name == name {
			return string(f.Value)
		}
	}
	return "<none>"
}

func TestParsesTextAndBinaryFieldsAndSeveralEntries(t *testing.T) {
	blob := []byte{0xff, 0x00, '\n', 0x80, '=', 'x'}
	first := "__CURSOR=s=a;i=1\n__REALTIME_TIMESTAMP=1700000000000000\nMESSAGE=hello = world\n" +
		binaryField("MESSAGE_ID", []byte("two\nlines")) + binaryField("BLOB", blob) + "\n"
	in := first + "\n" + // an extra blank line between entries
		"__CURSOR=s=a;i=2\nMESSAGE=second\nMESSAGE=repeated\n\n"
	got, err := parseAll(t, in, Limits{})
	if err != nil || len(got) != 2 {
		t.Fatalf("%d entries, %v", len(got), err)
	}
	if v := value(got[0], "MESSAGE"); v != "hello = world" {
		t.Errorf("text with an equals sign: %q", v)
	}
	if v := value(got[0], "MESSAGE_ID"); v != "two\nlines" {
		t.Errorf("binary form of text: %q", v)
	}
	if v := value(got[0], "BLOB"); v != string(blob) {
		t.Errorf("binary field: %q", v)
	}
	if n := len(got[1].Fields); n != 3 || value(got[1], "__CURSOR") != "s=a;i=2" {
		t.Errorf("second entry: %+v", got[1].Fields)
	}
	if got[0].Size != int64(len(first)) {
		t.Errorf("size %d, want %d", got[0].Size, len(first))
	}
}

func TestEmptyStreamHasNoEntries(t *testing.T) {
	for _, in := range []string{"", "\n\n"} {
		got, err := parseAll(t, in, Limits{})
		if err != nil || len(got) != 0 {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
}

func TestMalformedInput(t *testing.T) {
	for name, in := range map[string]string{
		"lowercase name":                "message=x\n\n",
		"name starts a digit":           "1A=x\n\n",
		"empty name":                    "=x\n\n",
		"name too long":                 strings.Repeat("A", 65) + "=x\n\n",
		"binary not ended by a newline": "BLOB\n\x03\x00\x00\x00\x00\x00\x00\x00abcX",
		"line without a field":          "just some text\nMESSAGE=x\n\n",
	} {
		_, err := parseAll(t, in, Limits{})
		if !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestTruncatedStreamsAreNotEntries(t *testing.T) {
	whole := "A=1\n" + binaryField("BLOB", []byte("0123456789")) + "\n"
	// The stream may end after any whole entry, but never inside one.
	for cut := 1; cut < len(whole); cut++ {
		got, err := parseAll(t, whole[:cut], Limits{})
		if len(got) != 0 || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("cut at %d: %d entries, %v", cut, len(got), err)
		}
	}
	if got, err := parseAll(t, whole, Limits{}); len(got) != 1 || err != nil {
		t.Fatalf("whole: %d entries, %v", len(got), err)
	}
}

func TestLongValuesAreCutNotRefused(t *testing.T) {
	long := strings.Repeat("x", 5000)
	in := "A=" + long + "\n" + binaryField("B", []byte(long)) + "C=short\n\n"
	got, err := parseAll(t, in, Limits{MaxFieldBytes: 100})
	if err != nil || len(got) != 1 {
		t.Fatalf("%d entries, %v", len(got), err)
	}
	e := got[0]
	if len(value(e, "A")) != 100 || len(value(e, "B")) != 100 || value(e, "C") != "short" {
		t.Errorf("lengths %d %d %q", len(value(e, "A")), len(value(e, "B")), value(e, "C"))
	}
	if strings.Join(e.Cut, ",") != "A,B" {
		t.Errorf("cut = %v", e.Cut)
	}
	// The stream carries on to the next entry after a cut value.
	got, err = parseAll(t, in+"A=next\n\n", Limits{MaxFieldBytes: 100})
	if err != nil || len(got) != 2 || value(got[1], "A") != "next" {
		t.Errorf("after the cut: %d entries, %v", len(got), err)
	}
}

func TestTooManyFieldsAndTooManyBytesInAnEntry(t *testing.T) {
	var b bytes.Buffer
	for i := range 10 {
		b.WriteString("F" + string(rune('A'+i)) + "=0123456789\n")
	}
	b.WriteString("\n")
	got, err := parseAll(t, b.String(), Limits{MaxFields: 4})
	if err != nil || len(got[0].Fields) != 4 || len(got[0].Cut) != 6 {
		t.Errorf("fields: %v %+v", err, got)
	}
	got, err = parseAll(t, b.String(), Limits{MaxEntryBytes: 25})
	if err != nil || len(got[0].Cut) == 0 {
		t.Errorf("bytes: %v %+v", err, got)
	}
	total := 0
	for _, f := range got[0].Fields {
		total += len(f.Value)
	}
	if total > 25 {
		t.Errorf("kept %d bytes", total)
	}
}
