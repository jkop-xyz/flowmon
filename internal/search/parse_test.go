package search

import (
	"net/netip"
	"testing"
)

func TestParse(t *testing.T) {
	const mac = "02:00:5e:10:20:30"
	tests := []struct {
		in   string
		kind Kind
		want string // address, MAC, prefix or text, as the Kind says
	}{
		{"192.168.88.20", KindIP, "192.168.88.20"},
		{"  192.168.88.20 ", KindIP, "192.168.88.20"},
		{"192.0.2.7:443", KindIP, "192.0.2.7"},
		{"2001:db8::1", KindIP, "2001:db8::1"},
		{"2001:DB8:0:0:0:0:0:1", KindIP, "2001:db8::1"},
		{"[2001:db8::1]", KindIP, "2001:db8::1"},
		{"[2001:db8::1]:443", KindIP, "2001:db8::1"},
		{"fe80::1%eth0", KindIP, "fe80::1"},
		{"::ffff:192.0.2.9", KindIP, "192.0.2.9"},
		{"::1", KindIP, "::1"},

		{mac, KindMAC, mac},
		{"02:00:5E:10:20:30", KindMAC, mac},
		{"02-00-5e-10-20-30", KindMAC, mac},
		{"0200.5e10.2030", KindMAC, mac},
		{"02005e102030", KindMAC, mac},
		{"02005E102030", KindMAC, mac},
		{"2:0:5e:10:20:30", KindMAC, mac},

		{"198.51.100.0/24", KindCIDR, "198.51.100.0/24"},
		{"198.51.100.77/24", KindCIDR, "198.51.100.0/24"},
		{"2001:db8:aa::/48", KindCIDR, "2001:db8:aa::/48"},
		{"::ffff:192.0.2.0/120", KindCIDR, "192.0.2.0/24"},
		{"192.168.88.1/32", KindCIDR, "192.168.88.1/32"},

		{"fe80::1%eth0/64", KindCIDR, "fe80::/64"},
		{"fe80::1%eth0", KindIP, "fe80::1"},

		// Not MACs: all zero, multicast or broadcast, and a bare number.
		{"00:00:00:00:00:00", KindText, "00:00:00:00:00:00"},
		{"ff:ff:ff:ff:ff:ff", KindText, "ff:ff:ff:ff:ff:ff"},
		{"01:00:5e:00:00:01", KindText, "01:00:5e:00:00:01"},
		{"123456789012", KindText, "123456789012"},
		{"1700000000000", KindText, "1700000000000"},

		{"", KindText, ""},
		{"kitchen", KindText, "kitchen"},
		{"192.168.88", KindText, "192.168.88"},
		{"192.168.88.", KindText, "192.168.88."},
		{"192.168.88.300", KindText, "192.168.88.300"},
		{"02:00:5e", KindText, "02:00:5e"},
		{"02:00:5e:10:20:3g", KindText, "02:00:5e:10:20:3g"},
		{"02:00:5e:10:20:30:40", KindText, "02:00:5e:10:20:30:40"},
		{"deadbeef", KindText, "deadbeef"},
		{"AS15169", KindText, "AS15169"},
		{"198.51.100.0/33", KindText, "198.51.100.0/33"},
		{"a/b", KindText, "a/b"},
	}
	for _, tc := range tests {
		got := Parse(tc.in)
		if got.Kind != tc.kind {
			t.Errorf("Parse(%q).Kind = %q, want %q", tc.in, got.Kind, tc.kind)
			continue
		}
		var s string
		switch got.Kind {
		case KindIP:
			s = got.Addr.String()
		case KindMAC:
			s = got.MAC.String()
		case KindCIDR:
			s = got.Prefix.String()
		default:
			s = got.Text
		}
		if s != tc.want {
			t.Errorf("Parse(%q) = %q, want %q", tc.in, s, tc.want)
		}
	}
}

func TestParseKeepsTheTrimmedText(t *testing.T) {
	if got := Parse("  Kitchen  ").Text; got != "Kitchen" {
		t.Errorf("Text = %q", got)
	}
	if got := Parse(" 192.0.2.1 ").Text; got != "192.0.2.1" {
		t.Errorf("Text = %q", got)
	}
	if !Parse("192.0.2.1").Addr.Is4() || Parse("::ffff:192.0.2.1").Addr != netip.MustParseAddr("192.0.2.1") {
		t.Error("IPv4-mapped addresses are unmapped")
	}
}
