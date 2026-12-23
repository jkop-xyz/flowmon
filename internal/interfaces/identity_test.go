package interfaces

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/exporters"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

func report(t *testing.T, r *Registry, index uint32, name string, at time.Time) {
	t.Helper()
	if _, err := r.SetName(ctx, exp, index, name, SourceSNMP, at); err != nil {
		t.Fatal(err)
	}
}

func hour(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }

func wantRoles(t *testing.T, what string, r *Registry, want map[uint32]Role) {
	t.Helper()
	for index, role := range want {
		if got := r.RoleOf(exp, index); got != role {
			t.Errorf("%s: number %d is %q, want %q", what, index, got, role)
		}
	}
}

type byInterface struct{ *Registry }

func (byInterface) ByInterface(netip.Addr) bool { return true }
func (b byInterface) Role(e netip.Addr, i uint32, at time.Time) classify.InterfaceRole {
	return b.RoleAt(e, i, at)
}

// direction is that of a download that enters by in and leaves by out.
func direction(r *Registry, in, out uint32, at time.Time) flow.Direction {
	c := classify.New(classify.DefaultLocalNetworks())
	c.SetInterfaces(byInterface{r})
	f := flow.Flow{Exporter: exp, Src: netip.MustParseAddr("203.0.113.9"), Dst: netip.MustParseAddr("192.168.88.20"), SrcPort: 443, DstPort: 50000, Protocol: 6,
		IngressInterface: in, EgressInterface: out, Start: at, End: at, Received: at}
	c.Classify(&f, at)
	return f.Direction
}

// Every case is checked in the running Registry and in one that loaded what it stored.
func bothWays(t *testing.T, live *Registry, check func(t *testing.T, r *Registry)) {
	t.Helper()
	t.Run("running", func(t *testing.T) { check(t, live) })
	loaded, err := Load(ctx, live.store)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("restarted", func(t *testing.T) { check(t, loaded) })
}

func TestARenumberAfterARenameMovesTheRole(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 1, "ether1", t0)
	report(t, r, 2, "ether2", t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
	rename(t, r, 1, "Fiber", hour(1))
	// A reboot swapped the numbers. SNMP can't take the user's name off number 1.
	report(t, r, 2, "ether1", hour(3))
	report(t, r, 1, "ether2", hour(3))
	check := func(t *testing.T, r *Registry) {
		wantRoles(t, "renumbered", r, map[uint32]Role{1: "", 2: RoleWAN})
		if wan := r.WAN(exp); len(wan) != 1 || wan[0].Index != 2 {
			t.Errorf("WAN %+v", wan)
		}
		allAre(t, "number 1 before the reboot", classes(r, 1, hour(0), hour(2)), classify.IfWAN)
		allAre(t, "number 2 before the reboot", classes(r, 2, hour(0), hour(2)), classify.IfLAN)
		for at, by := range map[time.Time][2]uint32{hour(0): {1, 2}, hour(2): {1, 2}, hour(4): {2, 1}} {
			if d := direction(r, by[0], by[1], at); d != flow.DirectionInbound {
				t.Errorf("a download at %v is %v", at, d)
			}
		}
	}
	bothWays(t, r, check)

	// The user says what number 1 is now. Its past stays the WAN's.
	setRoles(t, r, map[uint32]Role{1: RoleLAN, 2: RoleWAN})
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "marked", r, map[uint32]Role{1: RoleLAN, 2: RoleWAN})
		allAre(t, "number 1 before the reboot", classes(r, 1, hour(0), hour(2)), classify.IfWAN)
		allAre(t, "number 2 before the reboot", classes(r, 2, hour(0), hour(2)), classify.IfLAN)
	})
	// And names both as they are.
	rename(t, r, 2, "Fiber", hour(5))
	rename(t, r, 1, "Office", hour(6))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "named again", r, map[uint32]Role{1: RoleLAN, 2: RoleWAN})
		allAre(t, "number 1 before the reboot", classes(r, 1, hour(0), hour(2)), classify.IfWAN)
	})
}

func TestARenumberThatIsUndoneGivesTheRoleBack(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 1, "ether1", t0)
	report(t, r, 2, "ether2", t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
	rename(t, r, 1, "Fiber", hour(1))
	report(t, r, 2, "ether1", hour(3))
	report(t, r, 2, "ether2", hour(5))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "undone", r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
		allAre(t, "number 1", classes(r, 1, hour(2), hour(6)), classify.IfWAN)
		allAre(t, "number 2 in between", classes(r, 2, hour(4)), classify.IfWAN)
		allAre(t, "number 2", classes(r, 2, hour(2), hour(6)), classify.IfLAN)
	})
}

// The user took the name "Fiber" back, so the number has the name the router gave it, but from
// the user: SNMP can't rename it after a reboot either.
func TestARenumberAfterANameWasTakenBackLeavesOneWAN(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 1, "ether1", t0)
	report(t, r, 2, "ether2", t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
	rename(t, r, 1, "Fiber", hour(1))
	rename(t, r, 1, "ether1", hour(2))
	report(t, r, 1, "ether2", hour(4))
	report(t, r, 2, "ether1", hour(4))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "renumbered", r, map[uint32]Role{1: "", 2: RoleWAN})
		if wan := r.WAN(exp); len(wan) != 1 || wan[0].Index != 2 {
			t.Errorf("WAN %+v", wan)
		}
		for at, by := range map[time.Time][2]uint32{hour(3): {1, 2}, hour(5): {2, 1}} {
			if d := direction(r, by[0], by[1], at); d != flow.DirectionInbound {
				t.Errorf("a download at %v is %v", at, d)
			}
		}
	})
	// The next reboot swaps them back.
	report(t, r, 1, "ether1", hour(6))
	report(t, r, 2, "ether2", hour(6))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "swapped back", r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
		allAre(t, "number 1", classes(r, 1, hour(3), hour(7)), classify.IfWAN)
	})
}

// Number 2 gave up "lan" before number 1 got it, in the same instant: both are renames.
func TestTwoRenamesInTheSameInstantKeepTheirOrder(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 1, "wan", t0)
	report(t, r, 2, "lan", t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
	rename(t, r, 2, "Office", hour(1))
	rename(t, r, 1, "lan", hour(1))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "renamed", r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
		allAre(t, "number 1", classes(r, 1, hour(0), hour(2)), classify.IfWAN)
	})
}

// Number 1 kept the user's name when its Interface went to number 2.
func TestARoleSetByNameOnANumberOfNoKnownInterface(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 1, "ether1", t0)
	rename(t, r, 1, "Fiber", hour(1))
	report(t, r, 2, "ether1", hour(2))
	for _, byName := range []map[string]Role{{"Fiber": RoleLAN, "ether1": RoleWAN}, {"Fiber": RoleLAN}, {"ether1": RoleWAN}} {
		if err := r.SetRoles(ctx, exp, byName, nil); err != nil {
			t.Fatal(err)
		}
		bothWays(t, r, func(t *testing.T, r *Registry) {
			wantRoles(t, fmt.Sprint(byName), r, map[uint32]Role{1: byName["Fiber"], 2: byName["ether1"]})
		})
	}
}

// PPPoE comes back under a new number, and nothing takes the old one, which keeps its name.
func TestRenamingTheNewNumberOfARenumberKeepsTheRole(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 5, "pppoe-out1", t0)
	setRoles(t, r, map[uint32]Role{5: RoleWAN})
	report(t, r, 17, "pppoe-out1", hour(1))
	rename(t, r, 17, "Fiber", hour(3))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "renamed", r, map[uint32]Role{5: "", 17: RoleWAN})
		allAre(t, "each number in its time", append(classes(r, 5, hour(0)), classes(r, 17, hour(2), hour(4))...), classify.IfWAN)
	})
}

// "Fiber" was typed on the wrong port, which was marked. The user corrects the names.
func TestCorrectingNamesTypedOnTheWrongPort(t *testing.T) {
	for _, marked := range []map[uint32]Role{{1: RoleWAN}, {1: RoleLAN, 2: RoleWAN}} {
		t.Run(fmt.Sprint(marked), func(t *testing.T) {
			r, _ := Load(ctx, openStore(t))
			report(t, r, 1, "ether1", t0)
			report(t, r, 2, "ether2", t0)
			rename(t, r, 1, "Fiber", hour(1))
			setRoles(t, r, marked)
			rename(t, r, 1, "Office", hour(3))
			rename(t, r, 2, "Fiber", hour(5))
			bothWays(t, r, func(t *testing.T, r *Registry) {
				// A role is the Interface's, not the name's: the names don't move it.
				wantRoles(t, "corrected", r, map[uint32]Role{1: marked[1], 2: marked[2]})
				if wan := r.WAN(exp); len(wan) != 1 || marked[wan[0].Index] != RoleWAN {
					t.Errorf("WAN %+v", wan)
				}
				for _, index := range []uint32{1, 2} {
					at := classes(r, index, hour(0), hour(2), hour(4), hour(6))
					allAre(t, fmt.Sprintf("number %d at all times", index), at, at[3])
				}
			})
		})
	}
}

// The user swaps two names in place. Both numbers have the same name for a moment.
func TestSwappingTwoNamesSwapsTheRoles(t *testing.T) {
	for _, first := range []uint32{1, 2} {
		for _, gap := range []time.Duration{0, time.Second} {
			t.Run(fmt.Sprintf("number %d first, %v apart", first, gap), func(t *testing.T) {
				r, _ := Load(ctx, openStore(t))
				names := map[uint32]string{1: "wan", 2: "lan"}
				rename(t, r, 1, "wan", t0)
				rename(t, r, 2, "lan", t0)
				setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
				second := 3 - first
				rename(t, r, first, names[second], hour(1))
				rename(t, r, second, names[first], hour(1).Add(gap))
				bothWays(t, r, func(t *testing.T, r *Registry) {
					wantRoles(t, "swapped", r, map[uint32]Role{1: RoleLAN, 2: RoleWAN})
					allAre(t, "WAN, each number in its time", append(classes(r, 1, hour(0)), classes(r, 2, hour(2))...), classify.IfWAN)
					allAre(t, "LAN, each number in its time", append(classes(r, 2, hour(0)), classes(r, 1, hour(2))...), classify.IfLAN)
				})
			})
		}
	}
}

func TestMovingThreeNamesRoundMovesTheRoles(t *testing.T) {
	for _, order := range [][3]uint32{{1, 2, 3}, {1, 3, 2}, {2, 1, 3}, {2, 3, 1}, {3, 1, 2}, {3, 2, 1}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			r, _ := Load(ctx, openStore(t))
			for i, name := range []string{"wan", "lan", "wg"} {
				rename(t, r, uint32(i+1), name, t0)
			}
			setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN, 3: RoleTunnel})
			to := map[uint32]string{1: "lan", 2: "wg", 3: "wan"}
			for i, index := range order {
				rename(t, r, index, to[index], hour(1).Add(time.Duration(i)*time.Second))
			}
			bothWays(t, r, func(t *testing.T, r *Registry) {
				wantRoles(t, "moved round", r, map[uint32]Role{1: RoleLAN, 2: RoleTunnel, 3: RoleWAN})
			})
		})
	}
}

// Another Interface was called "Fiber" before, and SNMP says "ether3" is gone for good.
func TestANameWithALeftoverRoleTakesTheRoleOfTheRenamedInterface(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 1, "ether1", t0)
	report(t, r, 2, "ether2", t0)
	report(t, r, 3, "ether3", t0)
	rename(t, r, 2, "Fiber", hour(1))
	setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN, 3: RoleTunnel})
	report(t, r, 3, "ether9", hour(2))
	rename(t, r, 2, "Office", hour(3))
	rename(t, r, 1, "Fiber", hour(4))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "a past name of number 2", r, map[uint32]Role{1: RoleWAN, 2: RoleLAN, 3: ""})
	})
	rename(t, r, 1, "ether3", hour(5))
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "a name the router gave up", r, map[uint32]Role{1: RoleWAN, 2: RoleLAN, 3: ""})
	})
}

func TestSavingRolesKeepsThoseOfInterfacesWithNoNumberNow(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	report(t, r, 3, "pppoe-out1", t0)
	setRoles(t, r, map[uint32]Role{3: RoleWAN})
	report(t, r, 3, "ether5", hour(1))
	setRoles(t, r, map[uint32]Role{3: RoleLAN})
	bothWays(t, r, func(t *testing.T, r *Registry) {
		allAre(t, "before", classes(r, 3, hour(0)), classify.IfWAN)
		allAre(t, "after", classes(r, 3, hour(2)), classify.IfLAN)
	})
}

// A version before #367 left the role on the reported name when the user renamed a WAN.
func TestARoleRestoredAtStartIsRecordedOnce(t *testing.T) {
	for mode, want := range map[string]int{"interface": 1, "address": 0} {
		s := openStore(t)
		if err := s.SaveExporterRecord(ctx, flowstore.ExporterRecord{Address: exp, Status: string(exporters.StatusApproved), Role: string(exporters.RoleEdge), ClassificationMode: mode}); err != nil {
			t.Fatal(err)
		}
		_ = s.ReplaceMapping(ctx, flowstore.MappingRecord{Exporter: exp, Index: 1, Name: "ether1", Source: SourceSNMP, ValidFrom: t0}, nil, nil)
		_ = s.ReplaceMapping(ctx, flowstore.MappingRecord{Exporter: exp, Index: 1, Name: "Fiber", Source: SourceUser, ValidFrom: hour(1)}, nil, nil)
		if err := s.SetInterfaceRoles(ctx, exp, map[string]string{"ether1": "wan"}, nil); err != nil {
			t.Fatal(err)
		}
		before := time.Now().Add(-time.Second)
		for range 2 {
			r, err := Load(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			wantRoles(t, mode, r, map[uint32]Role{1: RoleWAN})
		}
		got, err := s.ClassificationChanges(ctx, before, time.Now().Add(time.Second), exp)
		if err != nil || len(got) != want {
			t.Fatalf("classified by %s: %+v, %v; want %d", mode, got, err, want)
		}
		if want > 0 && got[0].Description != "interface roles kept through a rename: Fiber is WAN" {
			t.Errorf("description %q", got[0].Description)
		}
	}
}

// A version before #367 could have both numbers of a renumbered Interface marked by hand.
func TestRolesMarkedByHandAfterARenumberSurviveAnUpgrade(t *testing.T) {
	s := openStore(t)
	for _, m := range []flowstore.MappingRecord{{Index: 1, Name: "ether1", Source: SourceSNMP, ValidFrom: t0}, {Index: 2, Name: "ether2", Source: SourceSNMP, ValidFrom: t0},
		{Index: 1, Name: "Fiber", Source: SourceUser, ValidFrom: hour(1)}, {Index: 2, Name: "ether1", Source: SourceSNMP, ValidFrom: hour(2)}} {
		m.Exporter = exp
		if err := s.ReplaceMapping(ctx, m, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetInterfaceRoles(ctx, exp, map[string]string{"Fiber": "lan", "ether1": "wan"}, nil); err != nil {
		t.Fatal(err)
	}
	r, err := Load(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	bothWays(t, r, func(t *testing.T, r *Registry) {
		wantRoles(t, "upgraded", r, map[uint32]Role{1: RoleLAN, 2: RoleWAN})
	})
}

// memory is a Persister without a database, whose role writes can fail.
type memory struct {
	mappings []flowstore.MappingRecord
	names    map[string]string
	indexes  map[uint32]string
	fail     func() bool
}

func (m *memory) InterfaceMappings(context.Context) ([]flowstore.MappingRecord, error) {
	return m.mappings, nil
}

func (m *memory) ReplaceMapping(_ context.Context, n flowstore.MappingRecord, names map[string]string, indexes map[uint32]string) error {
	if m.fail() {
		return errors.New("disk full")
	}
	m.names, m.indexes = names, indexes
	for i := range m.mappings {
		if m.mappings[i].Index == n.Index && m.mappings[i].ValidTo.IsZero() {
			m.mappings[i].ValidTo = n.ValidFrom
		}
	}
	m.mappings = append(m.mappings, n)
	return nil
}

func (m *memory) InterfaceRoles(context.Context) (map[netip.Addr]map[string]string, error) {
	return map[netip.Addr]map[string]string{exp: m.names}, nil
}

func (m *memory) InterfaceIndexRoles(context.Context) (map[netip.Addr]map[uint32]string, error) {
	return map[netip.Addr]map[uint32]string{exp: m.indexes}, nil
}

func (m *memory) SetInterfaceRoles(_ context.Context, _ netip.Addr, names map[string]string, indexes map[uint32]string) error {
	if m.fail() {
		return errors.New("disk full")
	}
	m.names, m.indexes = names, indexes
	return nil
}

func (m *memory) RestoreInterfaceRoles(ctx context.Context, e netip.Addr, names map[string]string, indexes map[uint32]string, _ time.Time, _ string) error {
	m.names, m.indexes = names, indexes
	return nil
}

// undecided says whether the mapping history can't tell which of the numbers is an Interface
// they share. They have one name, and the user gave that name
//   - to the last of the numbers that got it, or
//   - to a number that the router last had by another name, or
//   - to a number while the router had a third one by it.
func undecided(mappings []flowstore.MappingRecord, numbers []uint32, at time.Time) bool {
	now, router := map[uint32]flowstore.MappingRecord{}, map[uint32]string{}
	byRouter := map[string][]uint32{}
	for _, m := range mappings { // oldest first
		if m.ValidFrom.After(at) {
			continue
		}
		now[m.Index] = m
		if m.Source != SourceUser {
			router[m.Index] = m.Name
			byRouter[m.Name] = append(byRouter[m.Name], m.Index)
		}
	}
	last := now[numbers[0]]
	for _, i := range numbers {
		if now[i].Name != last.Name {
			return false
		}
		if now[i].ValidFrom.After(last.ValidFrom) {
			last = now[i]
		}
	}
	for i, m := range now {
		if m.Name == last.Name && m.Source == SourceUser && router[i] != m.Name {
			return true
		}
	}
	had := slices.DeleteFunc(byRouter[last.Name], func(i uint32) bool { return i == last.Index })
	return last.Source == SourceUser || len(had) == 0 || !slices.Contains(numbers, had[len(had)-1])
}

// One Interface is marked WAN once. Whatever is renamed and renumbered after that, there is
// never a second WAN, but for the numbers that undecided describes, and a restart changes no
// role at any time, not even when a write failed just before it.
func TestAnyRenamesAndRenumbersLeaveOneWAN(t *testing.T) {
	for seed := range uint64(3000) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		m := &memory{fail: func() bool { return false }}
		r, _ := Load(ctx, m)
		ports := []string{"ether1", "ether2", "ether3"} // by number
		var log []string
		for i, p := range ports {
			report(t, r, uint32(i+1), p, t0)
		}
		setRoles(t, r, map[uint32]Role{1: RoleWAN, 2: RoleLAN})
		flaky := func() bool { return seed%2 == 1 && rnd.IntN(4) == 0 }
		for step := 1; step <= 8; step++ {
			m.fail = flaky
			index := uint32(rnd.IntN(3) + 1)
			if rnd.IntN(3) > 0 {
				name := []string{"Fiber", "Office", "ether1", "ether2", "Lab"}[rnd.IntN(5)]
				_, err := r.SetName(ctx, exp, index, name, SourceUser, hour(step))
				log = append(log, fmt.Sprintf("%d: user %d %s %v", step, index, name, err))
			} else {
				rnd.Shuffle(len(ports), func(i, j int) { ports[i], ports[j] = ports[j], ports[i] })
				failed := false
				for i, p := range ports {
					_, err := r.SetName(ctx, exp, uint32(i+1), p, SourceSNMP, hour(step))
					log = append(log, fmt.Sprintf("%d: snmp %d %s %v", step, i+1, p, err))
					failed = failed || err != nil
				}
				if failed { // the next poll says it again
					m.fail = func() bool { return false }
					for i, p := range ports {
						report(t, r, uint32(i+1), p, hour(step))
					}
				}
			}
			if wan := r.WAN(exp); len(wan) > 1 {
				t.Fatalf("seed %d: WAN %+v after %q", seed, wan, log)
			}
			for h := 0; h <= step; h++ {
				at := hour(h).Add(time.Minute)
				var wan []uint32
				for index := uint32(1); index <= 3; index++ {
					if role := r.RoleAt(exp, index, at); role == classify.IfWAN {
						wan = append(wan, index)
					}
					if h == step && (r.RoleAt(exp, index, at) == classify.IfWAN) != (r.RoleOf(exp, index) == RoleWAN) {
						t.Fatalf("seed %d: number %d is %v now and %q by RoleOf, after %q", seed, index, r.RoleAt(exp, index, at), r.RoleOf(exp, index), log)
					}
				}
				if len(wan) > 1 && !undecided(m.mappings, wan, at) {
					t.Fatalf("seed %d: numbers %v are WAN in hour %d after %q", seed, wan, h, log)
				}
			}
			m.fail = func() bool { return false }
			saved := *m
			saved.mappings = slices.Clone(m.mappings)
			r2, err := Load(ctx, &saved)
			if err != nil {
				t.Fatal(err)
			}
			for index := uint32(1); index <= 3; index++ {
				for h := 0; h <= step; h++ {
					at := hour(h).Add(time.Minute)
					if live, loaded := r.RoleAt(exp, index, at), r2.RoleAt(exp, index, at); live != loaded {
						t.Fatalf("seed %d: number %d in hour %d is %v, and %v after a restart, after %q", seed, index, h, live, loaded, log)
					}
				}
			}
			if rnd.IntN(4) == 0 {
				r, m = r2, &saved
			}
		}
	}
}
