package domains

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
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
	if _, lookups := a.Size(); lookups > recent+4 {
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

// Each AdGuard Home source is polled on its own, so a lookup can arrive after later ones.
func TestALateLookupInsideARunOfAnotherName(t *testing.T) {
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	a := NewAttributor()
	for _, s := range []int{0, 60, 120} {
		a.Add([]Lookup{lookup(at(s), phone, "video.example", cdn)})
	}
	a.Add([]Lookup{lookup(at(30), phone, "ads.example", cdn)})
	for s, want := range map[int]string{10: "video.example", 31: "ads.example", 61: "video.example", 121: "video.example"} {
		if got := a.Name(phone, cdn, at(s)); got != want {
			t.Errorf("a Flow at %d s gets %q, want %q", s, got, want)
		}
	}
}

// A lookup that arrives so late that what was looked up after it is partly forgotten must
// not name the Flows that followed the forgotten ones.
func TestAVeryLateLookupNamesNoFlowWrong(t *testing.T) {
	const minutes = 10 * perPair
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	for _, c := range []struct {
		name  string
		names int
		late  string
	}{
		{"one name", 1, "ads.example"},
		{"one name, looked up again", 1, "n0.example"},
		{"names in turn", 3, "ads.example"},
	} {
		a := NewAttributor()
		name := func(m int) string { return fmt.Sprintf("n%d.example", m%c.names) }
		for m := range minutes {
			a.Add([]Lookup{lookup(at(m), phone, name(m), cdn)})
			a.Prune(at(m))
		}
		for m := 0; m < minutes; m += 7 {
			a.Add([]Lookup{lookup(at(m).Add(20*time.Second), phone, c.late, cdn)})
			a.Prune(at(minutes))
		}
		for m := range minutes {
			if got := a.Name(phone, cdn, at(m)); got != "" && got != name(m) {
				t.Fatalf("%s: a Flow right after a lookup of %s is named %s", c.name, name(m), got)
			}
		}
	}
}

// A pair forgotten for the memory limit doesn't come back with an older lookup, which later
// ones may have replaced.
// One pass drops two lookups of a run, and a late one lands between them.
func TestALateLookupBetweenTwoForgottenOnes(t *testing.T) {
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	a := NewAttributor()
	for _, m := range []int{540, 544, 545} {
		a.Add([]Lookup{lookup(at(m), phone, "a.example", cdn)})
	}
	for i := range recent - 1 {
		a.Add([]Lookup{lookup(at(546+i), phone, "c.example", cdn)})
	}
	a.Add([]Lookup{lookup(at(538), phone, "a.example", cdn)})
	a.Add([]Lookup{lookup(at(541), phone, "b.example", cdn)})
	if got := a.Name(phone, cdn, at(544).Add(30*time.Second)); got == "b.example" {
		t.Errorf("a Flow after a.example's lookup is named %q", got)
	}
}

func TestALateLookupOfAPairThatCameBack(t *testing.T) {
	a := NewAttributor()
	a.max = 100
	a.Add([]Lookup{lookup(t0.Add(time.Minute), phone, "video.example", cdn)})
	for i := range 100 {
		a.Add([]Lookup{lookup(t0.Add(time.Hour), phone, "other.example", netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))})
	}
	a.Add([]Lookup{lookup(t0.Add(2*time.Hour), phone, "video.example", cdn)})
	a.Add([]Lookup{lookup(t0, phone, "ads.example", cdn)})
	if got := a.Name(phone, cdn, t0.Add(2*time.Minute)); got == "ads.example" {
		t.Errorf("a Flow after the forgotten lookup is named %q", got)
	}
}

func TestALateLookupOfAForgottenPair(t *testing.T) {
	a := NewAttributor()
	a.max = 100
	a.Add([]Lookup{lookup(t0.Add(time.Minute), phone, "video.example", cdn)})
	addr := netip.MustParseAddr("198.18.0.0")
	for i := range 200 {
		addr = addr.Next()
		a.Add([]Lookup{lookup(t0.Add(time.Hour+time.Duration(i)*time.Second), laptop, "www.example.com", addr)})
	}
	a.Add([]Lookup{lookup(t0, phone, "ads.example", cdn)})
	if got := a.Name(phone, cdn, t0.Add(2*time.Minute)); got != "" {
		t.Errorf("a Flow that followed video.example is named %q", got)
	}
}

// lastFour is Attribution as Flowmon 2.8.0 did it: the last four lookups of a pair, for a day.
type lastFour []Lookup

func (o *lastFour) add(l Lookup) {
	i, _ := slices.BinarySearchFunc(*o, l, func(a, b Lookup) int { return a.Time.Compare(b.Time) })
	*o = slices.Insert(*o, i, l)
	*o = (*o)[max(0, len(*o)-4):]
}

func (o *lastFour) prune(now time.Time) {
	*o = slices.DeleteFunc(*o, func(l Lookup) bool { return now.Sub(l.Time) > Window+Skew })
}

// followed is the name of the last of ls a Flow that started at start followed.
func followed(ls []Lookup, start time.Time) string {
	var last Lookup
	for _, l := range ls {
		if !l.Time.After(start.Add(Skew)) && l.Time.After(last.Time) {
			last = l
		}
	}
	if start.Sub(last.Time) > Window {
		return ""
	}
	return last.Name
}

// Compared with every lookup that has arrived, a Flow never gets a wrong name, and always
// gets one where Flowmon 2.8.0 gave it. The lookups are of one address and come from two
// sources, the second polled every so often.
func TestNamesAgainstEveryLookup(t *testing.T) {
	for _, c := range []struct {
		name   string
		names  int
		gap    time.Duration // between lookups, on average
		poll   time.Duration // of the second source
		age    time.Duration // how long ago the Flows started, at most
		noName float64       // the share of Flows that may miss the name they followed
	}{
		{"in order, one name", 1, 5 * time.Minute, 0, longestFlow, 0},
		{"in order, three names", 3, 5 * time.Minute, 0, longestFlow, 0.2},
		{"polls 20 s apart", 2, 5 * time.Second, 20 * time.Second, time.Minute, 0},
		{"polls 10 min apart", 2, time.Minute, 10 * time.Minute, 10 * time.Minute, 0},
		{"polls that failed for hours", 2, time.Minute, 5 * time.Hour, longestFlow, 1},
		{"Reprocess, one name every 5 h", 1, 5 * time.Hour, 0, Window, 0},
		{"Reprocess, two names every 5 h", 2, 5 * time.Hour, 0, Window, 0},
		{"Reprocess, two names every 5 h, late", 2, 5 * time.Hour, 12 * time.Hour, Window, 0},
		{"Reprocess, one name every 10 min", 1, 10 * time.Minute, 0, Window, 0},
		{"Reprocess, one name every 10 min, late", 1, 10 * time.Minute, time.Hour, Window, 0},
		{"Reprocess, two names every 10 min, late", 2, 10 * time.Minute, time.Hour, Window, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var flows, wrong, missed, worse int
			for seed := range uint64(20) {
				rng := rand.New(rand.NewPCG(seed, 7))
				a, before := NewAttributor(), lastFour{}
				var arrived, waiting []Lookup
				arrive := func(ls ...Lookup) {
					a.Add(ls)
					for _, l := range ls {
						before.add(l)
					}
					arrived = append(arrived, ls...)
				}
				now, polled := t0, t0
				for range 300 {
					now = now.Add(time.Duration(rng.Int64N(int64(2*c.gap))) + 1)
					l := lookup(now, phone, fmt.Sprintf("n%d.example", rng.IntN(c.names)), cdn)
					if c.poll > 0 && rng.IntN(2) == 0 {
						waiting = append(waiting, l)
					} else {
						arrive(l)
					}
					if now.Sub(polled) >= c.poll {
						arrive(waiting...)
						waiting, polled = nil, now
					}
					a.Prune(now)
					before.prune(now)
					for range 5 {
						start := now.Add(-time.Duration(rng.Int64N(int64(c.age))))
						want, got := followed(arrived, start), a.Name(phone, cdn, start)
						flows++
						switch {
						case got == want:
							continue
						case got == "":
							missed++
						default:
							wrong++
						}
						if followed(before, start) == want {
							worse++
						}
					}
				}
			}
			t.Logf("%d Flows: %d with a wrong name, %d without theirs; Flowmon 2.8.0 named %d of these right", flows, wrong, missed, worse)
			if wrong > 0 || worse > 0 || float64(missed) > c.noName*float64(flows) {
				t.Errorf("%d wrong, %d worse than 2.8.0, %d of %d without a name", wrong, worse, missed, flows)
			}
		})
	}
}
