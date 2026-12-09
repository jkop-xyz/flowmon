package syslogrecv

import (
	"fmt"
	"net/netip"
	"strings"
)

// ParseAllowlist reads addresses and networks separated by commas, spaces or new lines:
// "192.168.88.1, 192.0.2.0/24, 2001:db8::/32". A bare address is that one address.
func ParseAllowlist(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == ';' }) {
		if strings.Contains(w, "/") {
			p, err := netip.ParsePrefix(w)
			if err != nil {
				return nil, fmt.Errorf("%q is not an address or a network like 192.0.2.0/24", w)
			}
			out = append(out, unmapPrefix(p).Masked())
			continue
		}
		a, err := netip.ParseAddr(w)
		if err != nil {
			return nil, fmt.Errorf("%q is not an address or a network like 192.0.2.0/24", w)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("list at least one sender address or network")
	}
	return out, nil
}

// unmapPrefix turns an IPv4-mapped IPv6 network (::ffff:192.0.2.0/120) into the IPv4 one.
func unmapPrefix(p netip.Prefix) netip.Prefix {
	if a := p.Addr(); a.Is4In6() && p.Bits() >= 96 {
		return netip.PrefixFrom(a.Unmap(), p.Bits()-96)
	}
	return p
}

// canon is the form of a sender address that is compared and counted: IPv4 as IPv4, and
// without the zone of a link-local IPv6 address ("fe80::1%eth0"), which no prefix contains.
func canon(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

func allowed(list []netip.Prefix, a netip.Addr) bool {
	a = canon(a)
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
