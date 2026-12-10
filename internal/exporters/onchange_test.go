package exporters

import (
	"net/netip"
	"slices"
	"testing"
)

func TestDecisionsAreAnnounced(t *testing.T) {
	r := load(t, Options{Persister: newMem()})
	var got []netip.Addr
	r.OnChange(func(a netip.Addr) {
		// The decision is in place when it is announced.
		if r.Status(a) == StatusApproved {
			t.Errorf("%s is still approved", a)
		}
		got = append(got, a)
	})
	a, b := netip.MustParseAddr("192.0.2.31"), netip.MustParseAddr("192.0.2.32")
	if _, err := r.Ignore(ctx, a, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := r.Forget(ctx, b); err != nil {
		t.Fatal(err)
	}
	if want := []netip.Addr{a, b}; !slices.Equal(got, want) {
		t.Errorf("announced %v, want %v", got, want)
	}
}
