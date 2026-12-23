package interfaces

import (
	"fmt"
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
