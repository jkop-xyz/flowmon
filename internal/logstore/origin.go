package logstore

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// IPFields are the names of Log Line fields known to hold an IP address. They are the
// one list in the code: the Logs page links the address in each of them to its Flows,
// and a Filter's Mention matches them. A sender that puts an address in a field of
// another name (syslog, #222) adds the name here.
var IPFields = []string{
	"remoteIp",  // Stalwart
	"remote_ip", // OpenTelemetry apps
	"client.address",
	"client_ip",
	"source.address",
	"src_ip",
	"net.peer.ip",
}

// Origin keeps lines that came from a place: a sender address in Senders, or a host
// name in Hosts (compared ignoring case). The zero Origin keeps every line.
type Origin struct {
	Senders []string
	Hosts   []string
}

// IsZero reports whether o keeps every line.
func (o Origin) IsZero() bool { return len(o.Senders) == 0 && len(o.Hosts) == 0 }

// Matches reports whether l came from o.
func (o Origin) Matches(l LogLine) bool {
	if o.IsZero() {
		return true
	}
	return slices.Contains(o.Senders, l.Sender) || slices.ContainsFunc(o.Hosts, func(h string) bool { return strings.EqualFold(h, l.Host) })
}

// MentionRegex matches ip as a whole address in a message: not as the start or end of a
// longer one (192.0.2.1 is not in 192.0.2.10 or 1192.0.2.1). It is RE2 syntax, which
// every engine takes.
func MentionRegex(ip string) string {
	return `(^|[^0-9A-Za-z:.])` + regexp.QuoteMeta(ip) + `($|[^0-9A-Za-z:.]|\.($|[^0-9A-Za-z]))`
}

// Mentions reports whether l names the address in Filter.Mention: as its sender, in
// one of IPFields, or in its message. re is MentionRegex of it, compiled once.
func (f Filter) Mentions(l LogLine, re *regexp.Regexp) bool {
	if f.Mention == "" {
		return true
	}
	if l.Sender == f.Mention {
		return true
	}
	for _, name := range IPFields {
		if l.Fields[name] == f.Mention {
			return true
		}
	}
	return re.MatchString(l.Message)
}

// validateWho checks Mention and Origin.
func (f Filter) validateWho() error {
	if f.Mention != "" {
		a, err := netip.ParseAddr(f.Mention)
		if err != nil || a.Zone() != "" || a.String() != f.Mention {
			return fmt.Errorf("%w: mention must be an IP address in its short form", ErrBadFilter)
		}
	}
	const most = 500
	if len(f.Origin.Senders) > most || len(f.Origin.Hosts) > most {
		return fmt.Errorf("%w: origin over %d values", ErrBadFilter, most)
	}
	return nil
}
