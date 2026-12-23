package domains

import (
	"net/netip"
	"slices"
	"sync"
	"time"
	"unique"

	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// Domain Attribution (ADR 0005): a Flow gets the name its Local Host looked up last,
// within Window before the Flow started, whose answer contained the Flow's Remote IP.
// Window is a day rather than the answer's TTL because devices keep using addresses
// long after their TTL ends.
const Window = 24 * time.Hour

// Skew is how far after a Flow's start a lookup may be logged and still count: the DNS
// server's clock and the Exporter's differ by up to a few seconds.
const Skew = 10 * time.Second

// A Flow is named when it is exported, by its start, so the lookup before the start is kept
// for as long as a Flow can last, however many came after it.
const longestFlow = rollup.MaxSpread

// Reach is how far back lookups can name a Flow exported now: to load at the start.
const Reach = Window + longestFlow + Skew

// What is kept is bounded, and the oldest go first.
const (
	// recent is how many of a pair's newest lookups are all kept. Each AdGuard Home source is
	// polled on its own, so another name's lookup can still arrive in between them. Of the
	// older ones, a repeated name counts twice at most (see thin).
	recent  = 16
	perPair = 64
	// maxLookups is about 110 MB of them, most being the only one of their pair.
	maxLookups = 500_000
)

// Lookup is a DNS lookup as Attribution needs it.
type Lookup struct {
	Time    time.Time
	Client  netip.Addr
	Name    string
	Answers []netip.Addr
}

// answerKey holds the addresses as 16 bytes, two thirds of a netip.Addr.
type answerKey struct{ client, answer [16]byte }

func keyOf(client, answer netip.Addr) answerKey { return answerKey{client.As16(), answer.As16()} }

type seen struct {
	at int64 // Unix nanoseconds
	// name is unknown when a lookup arrived among forgotten ones: whether one of those
	// came after it, and so names the Flows from here on, can't be told.
	name unique.Handle[string]
	// forgotten is when the newest forgotten lookup between the one before this and this one
	// was; 0 when none was.
	forgotten int64
}

var unknown = unique.Make("")

// Attributor finds the names Flows' Remote IPs were looked up as. It is safe for
// concurrent use.
type Attributor struct {
	mu      sync.Mutex
	byPair  map[answerKey][]seen // newest last
	lookups int                  // in all of byPair
	max     int
	// forgotten is when the newest lookup of the pairs dropped for max was.
	forgotten int64
}

// NewAttributor returns an empty Attributor.
func NewAttributor() *Attributor {
	return &Attributor{byPair: map[answerKey][]seen{}, max: maxLookups}
}

// Add records lookups. They may come in any order, and again.
func (a *Attributor) Add(ls []Lookup) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, l := range ls {
		if l.Name == "" || !l.Client.IsValid() {
			continue
		}
		s := seen{at: l.Time.UnixNano(), name: unique.Make(l.Name)}
		for _, ans := range l.Answers {
			ans = ans.Unmap()
			if !ans.IsValid() || ans.IsUnspecified() {
				continue // a blocked lookup's 0.0.0.0
			}
			k := keyOf(l.Client, ans)
			list := a.byPair[k]
			if len(list) == 0 && s.at <= a.forgotten {
				continue // the pair may have had later ones
			}
			if len(list) == 0 {
				s.forgotten = a.forgotten
			}
			a.set(k, insert(list, s))
		}
		for a.lookups > a.max {
			a.forgetOldest()
		}
	}
}

// set replaces a pair's lookups.
func (a *Attributor) set(k answerKey, list []seen) {
	a.lookups += len(list) - len(a.byPair[k])
	if len(list) == 0 {
		delete(a.byPair, k)
	} else {
		a.byPair[k] = list
	}
}

func insert(list []seen, s seen) []seen {
	i := len(list)
	for ; i > 0 && list[i-1].at >= s.at; i-- {
		if list[i-1].at == s.at && list[i-1].name == s.name {
			return list
		}
	}
	if i < len(list) {
		if next := &list[i]; s.at > next.forgotten {
			s.forgotten, next.forgotten = next.forgotten, 0
		} else if i == 0 || list[i-1].name == s.name || list[i-1].name == unknown {
			return list // it changes nothing that is known
		} else {
			s.name, s.forgotten = unknown, s.at
		}
	}
	list = thin(slices.Insert(list, i, s))
	if len(list) > perPair {
		list = forget(list, 0)
	}
	return list
}

// thin forgets the redundant lookups before the recent ones: of a run of one name only the
// first and the last say something, as long as they are within Window of each other.
func thin(list []seen) []seen {
	for k := len(list) - recent - 1; k >= 1; k-- {
		prev, next := list[k-1], list[k+1]
		if prev.name == list[k].name && next.name == list[k].name && next.at-prev.at <= int64(Window) {
			list = forget(list, k)
		}
	}
	return list
}

// forget drops the lookup at k, which is not the last, and notes when it was.
func forget(list []seen, k int) []seen {
	list[k+1].forgotten = max(list[k+1].forgotten, list[k].at)
	return slices.Delete(list, k, k+1)
}

// forgetOldest forgets the tenth of the pairs that were looked up longest ago.
func (a *Attributor) forgetOldest() {
	newest := make([]int64, 0, len(a.byPair))
	for _, list := range a.byPair {
		newest = append(newest, list[len(list)-1].at)
	}
	slices.Sort(newest)
	limit := newest[len(newest)/10]
	a.forgotten = max(a.forgotten, limit)
	for k, list := range a.byPair {
		if list[len(list)-1].at <= limit {
			a.set(k, nil)
		}
	}
}

// Name returns the name client looked up last before a Flow to remote that started at
// start, or "" when it didn't look it up within Window.
func (a *Attributor) Name(client, remote netip.Addr, start time.Time) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !client.IsValid() || !remote.IsValid() {
		return ""
	}
	list := a.byPair[keyOf(client, remote)]
	for i := len(list) - 1; i >= 0; i-- {
		s := list[i]
		if s.at > start.Add(Skew).UnixNano() {
			continue
		}
		if start.UnixNano()-s.at > int64(Window) {
			return ""
		}
		return s.name.Value()
	}
	return ""
}

// Prune forgets the lookups that can name neither a Flow exported at now or later nor one
// that started within Window before now, which a Reprocess may still name: those that a
// later lookup hides from all of these, and a pair's last once it is past Reach.
func (a *Attributor) Prune(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	hidden, gone := now.Add(-Window-Skew).UnixNano(), now.Add(-Reach).UnixNano()
	for k, list := range a.byPair {
		if list[len(list)-1].at < gone {
			a.forgotten = max(a.forgotten, list[len(list)-1].at)
			a.set(k, nil)
			continue
		}
		i := 0
		for i+1 < len(list) && list[i+1].at < hidden {
			i++
		}
		if i > 0 {
			list[i].forgotten = max(list[i].forgotten, list[i-1].at)
			a.set(k, slices.Clone(list[i:]))
		}
	}
}

// Size is how many pairs of a client and an answer address are kept, and how many lookups
// of them.
func (a *Attributor) Size() (pairs, lookups int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.byPair), a.lookups
}
