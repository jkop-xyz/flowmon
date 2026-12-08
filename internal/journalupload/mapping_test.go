package journalupload

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

func entry(pairs ...string) *Entry {
	e := &Entry{}
	for i := 0; i+1 < len(pairs); i += 2 {
		e.Fields = append(e.Fields, Field{pairs[i], []byte(pairs[i+1])})
	}
	return e
}

func TestMapsAQuadletLine(t *testing.T) {
	l := mapEntry(entry(
		"__CURSOR", "s=a;i=1;b=b;m=1;t=1;x=1", "__REALTIME_TIMESTAMP", "1700000000123456", "__MONOTONIC_TIMESTAMP", "99",
		"_BOOT_ID", "b", "_MACHINE_ID", "m", "_HOSTNAME", "pod1.example.test", "SYSLOG_IDENTIFIER", "conmon",
		"_SYSTEMD_UNIT", "web.service", "CONTAINER_NAME", "systemd-web", "CONTAINER_ID", "abc123",
		"PRIORITY", "4", "MESSAGE", "slow request", "_PID", "42",
	), "192.0.2.10")
	want := logstore.LogLine{
		Time: time.UnixMicro(1700000000123456).UTC(), Sender: "192.0.2.10", Host: "pod1.example.test", App: "conmon",
		Unit: "web.service", Container: "systemd-web", Severity: logstore.Warning, Message: "slow request",
	}
	if l.Time != want.Time || l.Sender != want.Sender || l.Host != want.Host || l.App != want.App || l.Unit != want.Unit ||
		l.Container != want.Container || l.Severity != want.Severity || l.Message != want.Message {
		t.Errorf("line = %+v", l)
	}
	wantFields := map[string]string{"__CURSOR": "s=a;i=1;b=b;m=1;t=1;x=1", "CONTAINER_ID": "abc123", "_PID": "42"}
	if len(l.Fields) != len(wantFields) {
		t.Errorf("fields = %v", l.Fields)
	}
	for k, v := range wantFields {
		if l.Fields[k] != v {
			t.Errorf("fields[%s] = %q", k, l.Fields[k])
		}
	}
}

func TestARootlessUnitIsTheUserUnit(t *testing.T) {
	l := mapEntry(entry("_SYSTEMD_UNIT", "user@1000.service", "_SYSTEMD_USER_UNIT", "web.service", "MESSAGE", "x"), "")
	if l.Unit != "web.service" || l.Fields["_SYSTEMD_UNIT"] != "user@1000.service" {
		t.Errorf("unit %q, fields %v", l.Unit, l.Fields)
	}
	l = mapEntry(entry("_SYSTEMD_USER_UNIT", "only-user.service", "MESSAGE", "x"), "")
	if l.Unit != "only-user.service" {
		t.Errorf("unit %q", l.Unit)
	}
}

func TestPriorityAndTimeFallBacks(t *testing.T) {
	for in, want := range map[string]logstore.Severity{"0": logstore.Emergency, "7": logstore.Debug, "3": logstore.Error, "9": logstore.Info, "x": logstore.Info, "": logstore.Info} {
		if l := mapEntry(entry("PRIORITY", in), ""); l.Severity != want {
			t.Errorf("PRIORITY %q = %v", in, l.Severity)
		}
	}
	if l := mapEntry(entry("MESSAGE", "no time"), ""); !l.Time.IsZero() {
		t.Errorf("time = %v", l.Time) // the Queue fills in a missing time
	}
}

func TestBinaryValuesStayIntact(t *testing.T) {
	e := &Entry{Fields: []Field{
		{"MESSAGE", []byte("bad \xff byte\x00 and a\nnewline")},
		{"BLOB", []byte{0xff, 0x00, 0x01}},
		{"TWICE", []byte("a")}, {"TWICE", []byte("b")},
	}}
	l := mapEntry(e, "")
	if l.Message != "bad � byte� and a\nnewline" {
		t.Errorf("message = %q", l.Message)
	}
	if l.Fields["MESSAGE"] != "base64:YmFkIP8gYnl0ZQAgYW5kIGEKbmV3bGluZQ==" {
		t.Errorf("raw message = %q", l.Fields["MESSAGE"])
	}
	if l.Fields["BLOB"] != "base64:/wAB" || l.Fields["TWICE"] != "a\nb" {
		t.Errorf("fields = %v", l.Fields)
	}
	if l := mapEntry(entry("MESSAGE", "two\nlines"), ""); l.Message != "two\nlines" || len(l.Fields) != 0 {
		t.Errorf("a multi-line message = %+v", l)
	}
}

func TestCutValuesAreNamed(t *testing.T) {
	e := entry("MESSAGE", "x")
	e.Cut = []string{"MESSAGE", "BIG"}
	if l := mapEntry(e, ""); l.Fields[CutField] != "MESSAGE,BIG" {
		t.Errorf("fields = %v", l.Fields)
	}
}

func TestParseCursor(t *testing.T) {
	c, ok := parseCursor("s=9cde;i=3878e0;b=4943;m=58;t=662236fd4ee27;x=2672")
	if !ok || c.seqnumID != "9cde" || c.seqnum != 0x3878e0 || c.realtime != 0x662236fd4ee27 {
		t.Errorf("%+v %v", c, ok)
	}
	for _, bad := range []string{"", "garbage", "s=a;i=zz;t=1", "i=1;t=1", "s=a;i=1"} {
		if _, ok := parseCursor(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestUnitComesFromTheMostSpecificField(t *testing.T) {
	// systemd's own line about a crash-looping quadlet: written by the manager, about web.service.
	l := mapEntry(entry("_SYSTEMD_UNIT", "user@1000.service", "_SYSTEMD_USER_UNIT", "manager.service", "USER_UNIT", "web.service", "MESSAGE", "Main process exited"), "")
	if l.Unit != "web.service" || l.Fields["_SYSTEMD_UNIT"] != "user@1000.service" || l.Fields["_SYSTEMD_USER_UNIT"] != "manager.service" {
		t.Errorf("unit %q, fields %v", l.Unit, l.Fields)
	}
	for _, c := range []struct {
		fields []string
		want   string
	}{
		{[]string{"UNIT", "a.service", "_SYSTEMD_UNIT", "init.scope"}, "a.service"},
		{[]string{"UNIT", "a.service", "USER_UNIT", "b.service"}, "b.service"},
		{[]string{"COREDUMP_UNIT", "c.service", "_SYSTEMD_UNIT", "systemd-coredump@0.service"}, "c.service"},
		{[]string{"COREDUMP_USER_UNIT", "d.service", "COREDUMP_UNIT", "c.service"}, "d.service"},
		{[]string{"_SYSTEMD_UNIT", "e.service"}, "e.service"},
	} {
		if l := mapEntry(entry(c.fields...), ""); l.Unit != c.want {
			t.Errorf("%v: unit %q, want %q", c.fields, l.Unit, c.want)
		}
	}
}

func TestRepeatedMessageAndHostAreKept(t *testing.T) {
	l := mapEntry(entry("MESSAGE", "first", "MESSAGE", "second", "_HOSTNAME", "a.example.test", "_HOSTNAME", "b.example.test"), "")
	if l.Message != "first\nsecond" || l.Host != "a.example.test" || l.Fields["_HOSTNAME"] != "a.example.test\nb.example.test" {
		t.Errorf("%q %q %v", l.Message, l.Host, l.Fields)
	}
	if l := mapEntry(entry("_HOSTNAME", "only.example.test"), ""); l.Host != "only.example.test" || len(l.Fields) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestTimePrefersWhenTheSenderWroteIt(t *testing.T) {
	l := mapEntry(entry("__REALTIME_TIMESTAMP", "1700000005000000", "_SOURCE_REALTIME_TIMESTAMP", "1700000001000000"), "")
	if !l.Time.Equal(time.UnixMicro(1700000001000000)) || len(l.Fields) != 0 {
		t.Errorf("time %v fields %v", l.Time, l.Fields)
	}
	l = mapEntry(entry("__REALTIME_TIMESTAMP", "1700000005000000", "_SOURCE_REALTIME_TIMESTAMP", "x"), "")
	if !l.Time.Equal(time.UnixMicro(1700000005000000)) {
		t.Errorf("time %v", l.Time)
	}
}

func TestMoreCutNamesAreCounted(t *testing.T) {
	e := entry("MESSAGE", "x")
	e.Cut, e.CutMore = []string{"A"}, 7
	if l := mapEntry(e, ""); l.Fields[CutField] != "A and 7 more" {
		t.Errorf("fields = %v", l.Fields)
	}
}

func TestForkIsRecognisedByHash(t *testing.T) {
	s := &seen{far: map[string]cursor{}}
	a, _ := parseCursor("s=a;i=5;t=10;x=h1")
	s.record(a)
	if s.isNew(a) {
		t.Error("the same entry is new")
	}
	fork, _ := parseCursor("s=a;i=5;t=10;x=h2")
	if !s.isNew(fork) {
		t.Error("another entry with the same seqnum is dropped")
	}
	s.record(fork)
	if s.isNew(fork) || !s.isNew(a) {
		t.Error("the state didn't start again from the fork")
	}
}
