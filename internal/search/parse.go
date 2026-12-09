// Package search recognises what was typed in the search box (see GLOSSARY.md, Search):
// an address, a MAC address, a network or text.
package search

import (
	"net/netip"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// Kind is what a query was recognised as.
type Kind string

// Kinds.
const (
	KindIP   Kind = "ip"
	KindMAC  Kind = "mac"
	KindCIDR Kind = "cidr"
	KindText Kind = "text"
)

// Query is a recognised search. Exactly the field of its Kind is set, besides Text, which
// is always the trimmed query.
type Query struct {
	Kind Kind
	// Text is the query as typed, trimmed.
	Text string
	// Addr is the address of a KindIP query: IPv4-mapped IPv6 addresses are unmapped and a
	// zone is dropped.
	Addr netip.Addr
	// MAC is the address of a KindMAC query.
	MAC flow.MAC
	// Prefix is the network of a KindCIDR query, masked.
	Prefix netip.Prefix
}

// Parse recognises q. Anything that is not an address, a MAC address or a network is text.
func Parse(q string) Query {
	q = strings.TrimSpace(q)
	out := Query{Kind: KindText, Text: q}
	if q == "" {
		return out
	}
	if m, ok := parseMAC(q); ok && !m.IsZero() && !m.Group() {
		out.Kind, out.MAC = KindMAC, m
		return out
	}
	if strings.Contains(q, "/") {
		if p, err := netip.ParsePrefix(withoutZone(q)); err == nil {
			a := p.Addr().WithZone("")
			bits := p.Bits()
			if a.Is4In6() && bits >= 96 {
				a, bits = a.Unmap(), bits-96
			}
			out.Kind, out.Prefix = KindCIDR, netip.PrefixFrom(a, bits).Masked()
			return out
		}
	}
	if a, ok := parseAddr(q); ok {
		out.Kind, out.Addr = KindIP, a
		return out
	}
	return out
}

// withoutZone drops the zone of an IPv6 network typed as fe80::1%eth0/64.
func withoutZone(q string) string {
	i, j := strings.Index(q, "%"), strings.Index(q, "/")
	if i < 0 || j < i {
		return q
	}
	return q[:i] + q[j:]
}

// parseAddr reads an address, also with a port ("192.0.2.1:443", "[2001:db8::1]:443") or in
// brackets.
func parseAddr(s string) (netip.Addr, bool) {
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().WithZone("").Unmap(), true
	}
	if t := strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"); t != s {
		s = t
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.WithZone("").Unmap(), true
}

// parseMAC reads a MAC address in the notations people paste: aa:bb:cc:dd:ee:ff,
// aa-bb-cc-dd-ee-ff (Windows), aabb.ccdd.eeff (Cisco), aabbccddeeff, either case, and
// colon-separated groups without their leading zero (a:b:c:1:2:3, as arp prints them).
func parseMAC(s string) (flow.MAC, bool) {
	var digits string
	switch {
	case strings.Contains(s, ":") || strings.Contains(s, "-"):
		sep := ":"
		if strings.Contains(s, "-") {
			sep = "-"
		}
		groups := strings.Split(s, sep)
		if len(groups) != 6 {
			return flow.MAC{}, false
		}
		for _, g := range groups {
			if len(g) == 0 || len(g) > 2 {
				return flow.MAC{}, false
			}
			digits += strings.Repeat("0", 2-len(g)) + g
		}
	case strings.Contains(s, "."):
		groups := strings.Split(s, ".")
		if len(groups) != 3 {
			return flow.MAC{}, false
		}
		for _, g := range groups {
			if len(g) != 4 {
				return flow.MAC{}, false
			}
			digits += g
		}
	default:
		// Twelve digits with no letter and no separator are far more likely a number (an ID,
		// a timestamp) than a MAC address, so only a letter makes a bare string one.
		if strings.Trim(s, "0123456789") == "" {
			return flow.MAC{}, false
		}
		digits = s
	}
	if len(digits) != 12 || !isHex(digits) {
		return flow.MAC{}, false
	}
	d := strings.ToLower(digits)
	var m flow.MAC
	for i := range m {
		m[i] = hexByte(d[2*i])<<4 | hexByte(d[2*i+1])
	}
	return m, true
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func hexByte(c byte) byte {
	if c >= 'a' {
		return c - 'a' + 10
	}
	return c - '0'
}
