package syslogrecv

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

func readAll(t *testing.T, in string) (msgs []string, cuts []bool) {
	t.Helper()
	fr := newFrameReader(bufio.NewReader(strings.NewReader(in)))
	for {
		m, cut, err := fr.Next()
		if len(m) > 0 {
			msgs, cuts = append(msgs, string(m)), append(cuts, cut)
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestFramesNewlineAndOctetCounting(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"newline", "<13>a\n<13>b\n", []string{"<13>a", "<13>b"}},
		{"crlf and no final newline", "<13>a\r\n<13>b", []string{"<13>a", "<13>b"}},
		{"octet counting", "5 <1>ab5 <1>cd", []string{"<1>ab", "<1>cd"}},
		{"octet counting holds a newline", "8 <1>a\nb\nc3 <2>", []string{"<1>a\nb\nc", "<2>"}},
		{"mixed, with a line feed after a frame", "5 <1>ab\n<13>x\n5 <1>yz", []string{"<1>ab", "<13>x", "<1>yz"}},
		{"digits that are no count", "2025-12-09 host x\n", []string{"2025-12-09 host x"}},
		{"digits then space but too long", "99999999 x\n", []string{"99999999 x"}},
		{"a number alone", "42\n", []string{"42"}},
		{"zero count is a line", "0 x\n", []string{"0 x"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := readAll(t, c.in)
			if strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestFramesCutLongMessages(t *testing.T) {
	long := strings.Repeat("x", MaxMessage+500)
	got, cuts := readAll(t, "<13>"+long+"\n<13>next\n")
	if len(got) != 2 || len(got[0]) != MaxMessage || !cuts[0] || got[1] != "<13>next" || cuts[1] {
		t.Errorf("newline framing: %d messages, first %d bytes", len(got), len(got[0]))
	}
	body := "<13>" + strings.Repeat("y", 70000)
	got, cuts = readAll(t, "70004 "+body+"<13>next\n")
	if len(got) != 2 || len(got[0]) != MaxMessage || !cuts[0] || got[1] != "<13>next" {
		t.Errorf("octet counting: %d messages", len(got))
	}
}

func TestFramesTruncatedOctetFrameIsKept(t *testing.T) {
	got, _ := readAll(t, "20 <13>short")
	if len(got) != 1 || got[0] != "<13>short" {
		t.Errorf("got %q", got)
	}
}
