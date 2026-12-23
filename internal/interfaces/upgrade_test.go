package interfaces

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// oldNames gives numbers names as version 2.8.0 stored them: SNMP and an Options Template
// don't replace a user's name, and roles stay on the names they were set on.
type oldNames struct {
	current map[uint32]flowstore.MappingRecord
	stored  []flowstore.MappingRecord
}

func (o *oldNames) set(index uint32, name, source string, at time.Time) {
	cur, ok := o.current[index]
	if ok && (cur.Name == name || priority(source) < priority(cur.Source)) {
		return
	}
	if o.current == nil {
		o.current = map[uint32]flowstore.MappingRecord{}
	}
	m := flowstore.MappingRecord{Exporter: exp, Index: index, Name: name, Source: source, ValidFrom: at}
	o.current[index], o.stored = m, append(o.stored, m)
}

// renamedByUser says whether the user named m's number, or one the router had by m's name.
func (o *oldNames) renamedByUser(m flowstore.MappingRecord) bool {
	named, had := map[uint32]bool{}, map[uint32]bool{m.Index: true}
	for _, b := range o.stored {
		named[b.Index] = named[b.Index] || b.Source == SourceUser
		had[b.Index] = had[b.Index] || b.Source != SourceUser && b.Name == m.Name
	}
	for index := range had {
		if had[index] && named[index] {
			return true
		}
	}
	return false
}

// save stores the names and the roles by name, as they were.
func (o *oldNames) save(t *testing.T, s Persister, roles map[string]string) {
	t.Helper()
	for _, m := range o.stored {
		if err := s.ReplaceMapping(ctx, m, roles, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func load(t *testing.T, s Persister) *Registry {
	t.Helper()
	r, err := Load(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The user named port 3, a reboot swapped it with the WAN's number, and the user marked every
// number as it is now. SNMP can't take the name off number 3, so by the names alone the port
// is number 1 now and "Spare" is its past name.
func TestAnUpgradeLeavesEachRoleOnTheNumberThatHasIt(t *testing.T) {
	var o oldNames
	for i, name := range []string{"ether1", "ether2", "ether3"} {
		o.set(uint32(i+1), name, SourceSNMP, t0)
	}
	o.set(3, "Spare", SourceUser, hour(1))
	o.set(1, "ether3", SourceSNMP, hour(2))
	o.set(3, "ether1", SourceSNMP, hour(2))
	s := openStore(t)
	o.save(t, s, map[string]string{"Spare": "wan", "ether2": "lan"})
	before := time.Now().Add(-time.Second)
	bothWays(t, load(t, s), func(t *testing.T, r *Registry) {
		wantRoles(t, "upgraded", r, map[uint32]Role{1: "", 2: RoleLAN, 3: RoleWAN})
		if wan := r.WAN(exp); len(wan) != 1 || wan[0].Index != 3 {
			t.Errorf("WAN %+v", wan)
		}
	})
	if got, err := s.ClassificationChanges(ctx, before, time.Now().Add(time.Second), exp); err != nil || len(got) != 0 {
		t.Errorf("changes %+v, %v; want none, no role moved", got, err)
	}
}

// PPPoE came back as number 17, nothing took number 5, and the user named 17, which lost it
// its role. It gets the role back, and number 5 keeps the one it had.
func TestAnUpgradeGivesARenamedInterfaceItsRoleBackAfterARenumber(t *testing.T) {
	var o oldNames
	o.set(5, "pppoe-out1", SourceSNMP, t0)
	o.set(17, "pppoe-out1", SourceSNMP, hour(1))
	o.set(17, "Fiber", SourceUser, hour(2))
	s := openStore(t)
	o.save(t, s, map[string]string{"pppoe-out1": "wan"})
	r := load(t, s)
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "upgraded", r, map[uint32]Role{5: RoleWAN, 17: RoleWAN})
	})
	// The router gives number 5 to another Interface, which has no role.
	report(t, r, 5, "ether7", hour(3))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "number 5 taken", r, map[uint32]Role{5: "", 17: RoleWAN})
	})
}

// Whatever version 2.8.0 stored, a number that showed a role shows it after the upgrade. When
// two numbers have one name, and only one of them is known to be the Interface of that name,
// that one does. A number that showed no role gets one only if the user renamed its Interface,
// and a second start changes nothing.
func TestAnyUpgradeKeepsTheRolesThatWereShown(t *testing.T) {
	for seed := range uint64(5000) {
		rnd := rand.New(rand.NewPCG(seed, 2))
		var o oldNames
		roles := map[string]string{}
		var log []string
		mark := func() {
			clear(roles)
			for index := uint32(1); index <= 3; index++ {
				if role := []string{"wan", "lan", ""}[rnd.IntN(3)]; role != "" && o.current[index].Name != "" {
					roles[o.current[index].Name] = role
				}
			}
			log = append(log, fmt.Sprintf("roles %v", roles))
		}
		ports := []string{"ether1", "ether2", "ether3"}
		for step := range 8 {
			switch n := rnd.IntN(4); {
			case step == 0 || n == 0:
				if step > 0 {
					rnd.Shuffle(len(ports), func(i, j int) { ports[i], ports[j] = ports[j], ports[i] })
				}
				for i, p := range ports {
					o.set(uint32(i+1), p, SourceSNMP, hour(step))
				}
				log = append(log, fmt.Sprintf("snmp %v", ports))
			case n == 1:
				mark()
			default:
				index, name := uint32(rnd.IntN(3)+1), []string{"Fiber", "Office", "ether1", "ether2"}[rnd.IntN(4)]
				o.set(index, name, SourceUser, hour(step))
				log = append(log, fmt.Sprintf("user %d %s", index, name))
			}
		}
		m := &memory{fail: func() bool { return false }}
		o.save(t, m, maps.Clone(roles))
		r := load(t, m)
		again := load(t, m)
		for index := uint32(1); index <= 3; index++ {
			cur := o.current[index]
			was, is := Role(roles[cur.Name]), r.RoleOf(exp, index)
			if second := again.RoleOf(exp, index); second != is {
				t.Fatalf("seed %d: number %d is %q, and %q after a second start, after %q", seed, index, is, second, log)
			}
			if is == was || was == "" && o.renamedByUser(cur) {
				continue
			}
			shared := false
			for other, n := range o.current {
				shared = shared || is == "" && other != index && n.Name == cur.Name && r.RoleOf(exp, other) == was
			}
			if !shared {
				t.Fatalf("seed %d: number %d was %q and is %q after %q", seed, index, was, is, log)
			}
		}
	}
}

// slowNames holds every write of a name until it is let go.
type slowNames struct {
	Persister
	started, release chan struct{}
}

func (s *slowNames) ReplaceMapping(ctx context.Context, m flowstore.MappingRecord, byName map[string]string, byIndex map[uint32]string) error {
	close(s.started)
	<-s.release
	return s.Persister.ReplaceMapping(ctx, m, byName, byIndex)
}

// Ingest reports the names of every Options Template record itself, so one that is no news
// must not wait for the write of another.
func TestANameThatIsNoNewsDoesNotWaitForTheStore(t *testing.T) {
	m := &memory{fail: func() bool { return false }}
	r := load(t, m)
	router2 := netip.MustParseAddr("192.168.88.2")
	name := func(e netip.Addr, index uint32, name, source string) {
		if _, err := r.SetName(ctx, e, index, name, source, t0); err != nil {
			t.Error(err)
		}
	}
	name(exp, 1, "ether1", SourceOptions)
	name(exp, 2, "ether2", SourceOptions)
	name(exp, 2, "Fiber", SourceUser)

	slow := &slowNames{Persister: m, started: make(chan struct{}), release: make(chan struct{})}
	r.store = slow
	var written, reported = make(chan struct{}), make(chan struct{})
	go func() { defer close(written); name(router2, 1, "ether1", SourceSNMP) }()
	<-slow.started
	go func() {
		defer close(reported)
		name(exp, 1, "ether1", SourceOptions)
		name(exp, 2, "ether2", SourceOptions) // the user's name stays
	}()
	select {
	case <-reported:
	case <-time.After(5 * time.Second):
		t.Error("a name that was reported again waits for another name's store write")
	}
	close(slow.release)
	<-written
	<-reported
}

// The mapping history grows with every reconnect, and the replay of it is most of the work of
// a change. It runs once, and not while mu keeps the classifier waiting.
func TestAChangeReplaysTheHistoryOnce(t *testing.T) {
	r, _ := Load(ctx, nil)
	for i := range 300 {
		report(t, r, uint32(i+1), fmt.Sprintf("ether%d", i+1), hour(i))
	}
	replay := testing.AllocsPerRun(5, func() { identify(r.mappings[exp]) })
	n := 300
	change := testing.AllocsPerRun(5, func() {
		n++
		report(t, r, 1, fmt.Sprintf("pppoe-out%d", n), hour(n))
	})
	if change > 1.5*replay {
		t.Errorf("a change allocates %.0f times and one replay %.0f: the history is replayed more than once", change, replay)
	}
}
