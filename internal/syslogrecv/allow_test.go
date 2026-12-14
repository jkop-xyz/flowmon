package syslogrecv

import (
	"net/netip"
	"testing"
	"time"
)

func TestAllowlist(t *testing.T) {
	list, err := ParseAllowlist("192.168.88.1, 192.0.2.0/24\n2001:db8::/32 ::ffff:198.51.100.7")
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]bool{
		"192.168.88.1":     true,
		"192.168.88.2":     false,
		"192.0.2.200":      true,
		"192.0.3.1":        false,
		"2001:db8::1":      true,
		"2001:db9::1":      false,
		"198.51.100.7":     true,
		"::ffff:192.0.2.9": true,
	} {
		if got := allowed(list, netip.MustParseAddr(addr)); got != want {
			t.Errorf("allowed(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestAllowlistRejects(t *testing.T) {
	for _, in := range []string{"", "  ", "192.0.2.0/33", "example.com", "192.0.2.1, nope"} {
		if _, err := ParseAllowlist(in); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(10)
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	now := time.Unix(1000, 0)
	for i := range 10 {
		if !l.allow(a, now) {
			t.Fatalf("line %d refused inside the burst", i)
		}
	}
	if l.allow(a, now) {
		t.Error("line 11 allowed in the same instant")
	}
	if !l.allow(b, now) {
		t.Error("another sender shares the first one's limit")
	}
	if !l.allow(a, now.Add(200*time.Millisecond)) {
		t.Error("the bucket doesn't refill")
	}
	// A TCP sender is told to wait, in proportion to how far over it is.
	for range 9 {
		l.reserve(b, now)
	}
	if w := l.reserve(b, now); w < 90*time.Millisecond || w > 110*time.Millisecond {
		t.Errorf("wait = %v, want about 100ms", w)
	}
	l.sweep(now.Add(2 * time.Minute))
	if len(l.m) != 0 {
		t.Error("quiet senders are kept")
	}
}

func TestLinkLocalSenderWithAZoneMatches(t *testing.T) {
	list, _ := ParseAllowlist("fe80::/10")
	if !allowed(list, netip.MustParseAddr("fe80::1%eth0")) {
		t.Error("a zoned link-local address is refused")
	}
	l := newLimiter(1)
	now := time.Unix(1000, 0)
	if !l.allow(netip.MustParseAddr("fe80::1%eth0"), now) || l.allow(netip.MustParseAddr("fe80::1%eth1"), now) {
		t.Error("one address under two zones has two buckets")
	}
}

func TestLimiterMapIsBounded(t *testing.T) {
	l := newLimiter(5)
	l.maxSenders = 3
	now := time.Unix(1000, 0)
	for i := range 50 {
		l.allow(netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}), now)
	}
	if len(l.m) > 4 {
		t.Errorf("%d buckets", len(l.m))
	}
	// Past the cap, senders share one bucket: 5 lines in all, not 5 each.
	if l.allow(netip.MustParseAddr("198.51.100.9"), now) {
		t.Error("a new sender past the cap got a bucket of its own")
	}
}
