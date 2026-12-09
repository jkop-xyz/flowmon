package logstore

import (
	"regexp"
	"testing"
)

func TestMentionRegexMatchesWholeAddresses(t *testing.T) {
	re := regexp.MustCompile(MentionRegex("198.51.100.7"))
	for msg, want := range map[string]bool{
		"198.51.100.7":                      true,
		"auth failed for 198.51.100.7":      true,
		"from 198.51.100.7.":                true,
		"from 198.51.100.7, then":           true,
		"[198.51.100.7]:25":                 true,
		"from 198.51.100.70":                false,
		"from 198.51.100.7.4":               false,
		"from 8198.51.100.7":                false,
		"from 198x51y100z7":                 false,
		"ip=198.51.100.7 port=25":           true,
		"from ::ffff:198.51.100.7":          true,
		"unrelated 198.51.100.17 and 1.2.3": false,
		"198.51.100.7:51234":                true,
		"peer=198.51.100.7:51234 ok":        true,
		"addr:198.51.100.7":                 true,
		"198.51.100.7: refused":             true,
		"198.51.100.7:abc":                  false,
		"198.51.100.70:25":                  false,
	} {
		if got := re.MatchString(msg); got != want {
			t.Errorf("%q: matched = %v, want %v", msg, got, want)
		}
	}
}

func TestMentionNeedsAnAddress(t *testing.T) {
	for in, ok := range map[string]bool{"198.51.100.7": true, "2001:db8::1": true, "mail.example": false, "198.51.100.7%eth0": false, "2001:DB8::1": false} {
		err := Filter{Mention: in}.Validate()
		if (err == nil) != ok {
			t.Errorf("Mention %q: err = %v, want ok = %v", in, err, ok)
		}
	}
}

func TestOriginMatchesSenderOrHostIgnoringCase(t *testing.T) {
	o := Origin{Senders: []string{"192.0.2.10"}, Hosts: []string{"Pod1"}}
	for _, c := range []struct {
		l    LogLine
		want bool
	}{
		{LogLine{Sender: "192.0.2.10", Host: "other"}, true},
		{LogLine{Sender: "192.0.2.11", Host: "pod1"}, true},
		{LogLine{Sender: "192.0.2.11", Host: "pod2"}, false},
	} {
		if got := o.Matches(c.l); got != c.want {
			t.Errorf("%+v: %v, want %v", c.l, got, c.want)
		}
	}
	if !(Origin{}).Matches(LogLine{}) {
		t.Error("zero Origin must keep every line")
	}
}

func TestMentionRegexIPv6(t *testing.T) {
	re := regexp.MustCompile(MentionRegex("2001:db8::1"))
	for msg, want := range map[string]bool{
		"from 2001:db8::1":      true,
		"[2001:db8::1]:25 open": true,
		"from 2001:DB8::1":      true,
		"from 2001:db8::10":     false,
		"from 2001:db8::1:5":    false,
		"from 12001:db8::1":     false,
		"from 2001:0db8::1":     false,
	} {
		if got := re.MatchString(msg); got != want {
			t.Errorf("%q: matched = %v, want %v", msg, got, want)
		}
	}
}

func TestOriginHostsGiveWayToOtherSenders(t *testing.T) {
	o := Origin{Hosts: []string{"mail"}, HostsExceptSenders: []string{"192.0.2.77"}}
	if o.Matches(LogLine{Sender: "192.0.2.77", Host: "mail"}) || !o.Matches(LogLine{Sender: "192.0.2.5", Host: "MAIL"}) {
		t.Error("a host name must not claim a line of a sender in HostsExceptSenders")
	}
	if (Origin{None: true}).Matches(LogLine{}) || (Origin{None: true}).IsZero() {
		t.Error("None keeps nothing")
	}
}
