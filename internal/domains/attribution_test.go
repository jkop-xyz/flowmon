package domains

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/rollup"
)

var (
	t0     = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	phone  = netip.MustParseAddr("192.168.88.44")
	laptop = netip.MustParseAddr("192.168.88.45")
	cdn    = netip.MustParseAddr("151.101.0.81")
)

func lookup(at time.Time, client netip.Addr, name string, answers ...netip.Addr) Lookup {
	return Lookup{Time: at, Client: client, Name: name, Answers: answers}
}

func TestLatestLookupBeforeTheFlowWins(t *testing.T) {
	a := NewAttributor()
	a.Add([]Lookup{
		lookup(t0.Add(-2*time.Hour), phone, "www.bbc.co.uk", cdn),
		lookup(t0.Add(-time.Minute), phone, "www.theguardian.com", cdn),
		lookup(t0.Add(time.Hour), phone, "later.example", cdn), // after the Flow
	})
	if got := a.Name(phone, cdn, t0); got != "www.theguardian.com" {
		t.Errorf("Name = %q, want the latest lookup before the Flow", got)
	}
	if got := a.Name(phone, cdn, t0.Add(2*time.Hour)); got != "later.example" {
		t.Errorf("a later Flow: %q", got)
	}
	// A lookup logged a few seconds after the Flow started (clocks differ) counts.
	a.Add([]Lookup{lookup(t0.Add(3*time.Hour+5*time.Second), phone, "skewed.example", cdn)})
	if got := a.Name(phone, cdn, t0.Add(3*time.Hour)); got != "skewed.example" {
		t.Errorf("a lookup 5 s after the start: %q", got)
	}
}

func TestOnlyTheSameHostWithinADay(t *testing.T) {
	a := NewAttributor()
	a.Add([]Lookup{lookup(t0.Add(-time.Hour), laptop, "www.example.com", cdn)})
	if got := a.Name(phone, cdn, t0); got != "" {
		t.Errorf("another host's lookup counted: %q", got)
	}
	if got := a.Name(laptop, cdn, t0.Add(Window)); got != "" {
		t.Errorf("a lookup over a day before: %q", got)
	}
	if got := a.Name(laptop, cdn, t0.Add(Window-2*time.Hour)); got != "www.example.com" {
		t.Errorf("within the day: %q", got)
	}
}

func TestBlockedAndIPv6(t *testing.T) {
	a := NewAttributor()
	v6 := netip.MustParseAddr("2a04:4e42::81")
	client6 := netip.MustParseAddr("fd00::44")
	a.Add([]Lookup{
		lookup(t0.Add(-time.Minute), phone, "ads.example", netip.MustParseAddr("0.0.0.0")),
		lookup(t0.Add(-time.Minute), client6, "www.example.org", v6),
		lookup(t0.Add(-time.Minute), netip.MustParseAddr("::ffff:192.168.88.44"), "mapped.example", cdn),
	})
	if pairs, _ := a.Size(); pairs != 2 {
		t.Errorf("kept %d pairs; a blocked lookup's 0.0.0.0 must not be kept", pairs)
	}
	if got := a.Name(client6, v6, t0); got != "www.example.org" {
		t.Errorf("IPv6: %q", got)
	}
	if got := a.Name(phone, cdn, t0); got != "mapped.example" {
		t.Errorf("an IPv4-mapped client: %q", got)
	}
}

func TestPruneAndDuplicates(t *testing.T) {
	a := NewAttributor()
	l := lookup(t0, phone, "www.example.com", cdn, netip.MustParseAddr("151.101.64.81"))
	same := lookup(t0, phone, "other.example", cdn) // at the same moment
	a.Add([]Lookup{l, l})
	a.Add([]Lookup{same, l, same})
	if pairs, lookups := a.Size(); pairs != 2 || lookups != 3 {
		t.Fatalf("duplicates kept: %d lookups in %d pairs", lookups, pairs)
	}
	a.Prune(t0.Add(Window + rollup.MaxSpread))
	if pairs, _ := a.Size(); pairs != 2 {
		t.Error("pruned a lookup a Flow may still need")
	}
	a.Prune(t0.Add(Window + rollup.MaxSpread + Skew + time.Second))
	if pairs, _ := a.Size(); pairs != 0 {
		t.Error("kept a lookup past the window")
	}
}

// The lookup a Flow followed is still known when the Flow is exported, up to the longest
// Flow there is, whatever was looked up on the same address since.
func TestLaterLookupsDontHideTheOneBeforeTheFlow(t *testing.T) {
	other := func(i int) string { return string(rune('a'+i%26)) + ".example" }
	for _, c := range []struct {
		name    string
		every   time.Duration
		exports time.Duration // after the Flow's start
		later   func(i int) string
	}{
		{"one name every minute, RouterOS's 30 min active timeout", time.Minute, 30 * time.Minute, func(int) string { return "video.example" }},
		{"one name every 15 s, a 1 min active timeout", 15 * time.Second, time.Minute, func(int) string { return "video.example" }},
		{"one name every second for hours", time.Second, rollup.MaxSpread, func(int) string { return "video.example" }},
		{"other names on the same address", 12 * time.Second, time.Minute, other},
		{"another name every minute", time.Minute, 30 * time.Minute, other},
	} {
		a := NewAttributor()
		a.Add([]Lookup{lookup(t0.Add(-time.Second), phone, "video.example", cdn)})
		n := 0
		for at := t0.Add(12 * time.Second); !at.After(t0.Add(c.exports)); at = at.Add(c.every) {
			a.Add([]Lookup{lookup(at, phone, c.later(n), cdn)})
			if n++; n%60 == 0 {
				a.Prune(at)
			}
		}
		a.Prune(t0.Add(c.exports))
		if got := a.Name(phone, cdn, t0); got != "video.example" {
			t.Errorf("%s: a Flow exported %v after its start gets %q", c.name, c.exports, got)
		}
	}
	// A lookup a day before a long Flow's start is still there at its end.
	a := NewAttributor()
	a.Add([]Lookup{lookup(t0.Add(-Window+time.Minute), phone, "video.example", cdn)})
	a.Prune(t0.Add(30 * time.Minute))
	if got := a.Name(phone, cdn, t0); got != "video.example" {
		t.Errorf("a lookup a day before the start of a 30 min Flow: %q", got)
	}
}

// A name looked up again and again for days names Flows all along, and only while its
// lookups are less than a day old.
func TestALongRunOfOneName(t *testing.T) {
	a := NewAttributor()
	end := t0.Add(4 * 24 * time.Hour)
	for at := t0; !at.After(end); at = at.Add(time.Minute) {
		a.Add([]Lookup{lookup(at, phone, "video.example", cdn)})
		a.Prune(at)
		for _, ago := range []time.Duration{0, 30 * time.Minute, rollup.MaxSpread} {
			if start := at.Add(-ago); !start.Before(t0) && a.Name(phone, cdn, start) != "video.example" {
				t.Fatalf("after %v, a Flow that started %v ago has no name", at.Sub(t0), ago)
			}
		}
	}
	if _, lookups := a.Size(); lookups > 5 {
		t.Errorf("%d lookups kept of one name", lookups)
	}
	if got := a.Name(phone, cdn, end.Add(Window+time.Second)); got != "" {
		t.Errorf("a day after the last lookup: %q", got)
	}
	// Two lookups over a day apart don't name what started long after the first.
	b := NewAttributor()
	b.Add([]Lookup{lookup(t0, phone, "video.example", cdn), lookup(t0.Add(Window+2*time.Hour), phone, "video.example", cdn)})
	if got := b.Name(phone, cdn, t0.Add(Window+time.Hour)); got != "" {
		t.Errorf("a lookup 25 h before the start: %q", got)
	}
}

// What is kept has a limit for one client and address and in total, and the newest stay.
func TestLookupsAreBounded(t *testing.T) {
	a := NewAttributor()
	a.max = 1000
	for i := range 10 * perPair {
		a.Add([]Lookup{lookup(t0.Add(time.Duration(i)*time.Second), phone, fmt.Sprintf("n%d.example", i), cdn)})
	}
	if _, lookups := a.Size(); lookups != perPair {
		t.Errorf("%d lookups kept for one client and address, want %d", lookups, perPair)
	}
	last := t0.Add(10 * perPair * time.Second)
	if got := a.Name(phone, cdn, last); got != fmt.Sprintf("n%d.example", 10*perPair-1) {
		t.Errorf("the newest lookup gives %q", got)
	}
	addr := netip.MustParseAddr("198.18.0.0")
	for i := range 5000 {
		addr = addr.Next()
		a.Add([]Lookup{lookup(last.Add(time.Duration(i)*time.Second), laptop, "www.example.com", addr)})
		if pairs, lookups := a.Size(); lookups > a.max || pairs > lookups {
			t.Fatalf("%d lookups in %d pairs kept, want at most %d", lookups, pairs, a.max)
		}
	}
	if _, lookups := a.Size(); lookups < a.max*8/10 {
		t.Errorf("only %d lookups left of at most %d", lookups, a.max)
	}
	if got := a.Name(laptop, addr, last.Add(5000*time.Second)); got != "www.example.com" {
		t.Errorf("the newest lookup gives %q", got)
	}
	if got := a.Name(phone, cdn, last); got != "" {
		t.Errorf("the pair looked up longest ago is still there: %q", got)
	}
	a.Prune(last.Add(48 * time.Hour))
	if pairs, lookups := a.Size(); pairs != 0 || lookups != 0 {
		t.Errorf("%d lookups in %d pairs left after two days", lookups, pairs)
	}
}
