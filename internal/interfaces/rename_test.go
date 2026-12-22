package interfaces

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
)

// rename is a user's rename of an interface number.
func rename(t *testing.T, r *Registry, index uint32, name string, at time.Time) {
	t.Helper()
	if _, err := r.SetName(ctx, exp, index, name, SourceUser, at); err != nil {
		t.Fatal(err)
	}
}

func setRoles(t *testing.T, r *Registry, byIndex map[uint32]Role) {
	t.Helper()
	if err := r.SetRoles(ctx, exp, nil, byIndex); err != nil {
		t.Fatal(err)
	}
}

// classes is how Flows over an interface number are classified at each time.
func classes(r *Registry, index uint32, at ...time.Time) []classify.InterfaceRole {
	var out []classify.InterfaceRole
	for _, t := range at {
		out = append(out, r.RoleAt(exp, index, t))
	}
	return out
}

func allAre(t *testing.T, what string, got []classify.InterfaceRole, want classify.InterfaceRole) {
	t.Helper()
	for i, g := range got {
		if g != want {
			t.Errorf("%s: time %d is %v, want %v", what, i, g, want)
		}
	}
}

func TestARenameKeepsTheRole(t *testing.T) {
	s := openStore(t)
	r, _ := Load(ctx, s)
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceSNMP, t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN})
	first, second, third, back := t0.Add(time.Minute), t0.Add(time.Hour+time.Minute), t0.Add(2*time.Hour+time.Minute), t0.Add(3*time.Hour+time.Minute)

	rename(t, r, 1, "Fiber", t0.Add(time.Hour))
	if r.RoleOf(exp, 1) != RoleWAN {
		t.Errorf("after a rename: %q", r.RoleOf(exp, 1))
	}
	rename(t, r, 1, "Fiber uplink", t0.Add(2*time.Hour))
	allAre(t, "after two renames, each name's Flows", classes(r, 1, first, second, third), classify.IfWAN)
	// SNMP goes on reporting its name, and then another: the user's name and its role stay.
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceSNMP, third)
	_, _ = r.SetName(ctx, exp, 1, "sfp1", SourceSNMP, third.Add(time.Minute))
	allAre(t, "after SNMP renamed it", classes(r, 1, first, second, third.Add(2*time.Minute)), classify.IfWAN)
	rename(t, r, 1, "ether1", t0.Add(3*time.Hour))
	allAre(t, "after a rename back", classes(r, 1, first, second, third, back), classify.IfWAN)
	// One Interface is one role in what the classification history describes.
	if got := r.Roles(exp); len(got) != 1 || got["ether1"] != RoleWAN {
		t.Errorf("roles %+v", got)
	}
	r2, err := Load(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	allAre(t, "after a restart", classes(r2, 1, first, second, third, back), classify.IfWAN)
}

func TestARoleSetAfterARenameCoversTheFlowsBeforeIt(t *testing.T) {
	r, _ := Load(ctx, openStore(t))
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceSNMP, t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN})
	rename(t, r, 1, "Fiber", t0.Add(time.Hour))
	before, after := t0.Add(time.Minute), t0.Add(2*time.Hour)
	// The page saves the roles of the numbers it lists. Reprocess asks for both times.
	setRoles(t, r, map[uint32]Role{1: RoleWAN})
	allAre(t, "saved again", classes(r, 1, before, after), classify.IfWAN)
	setRoles(t, r, map[uint32]Role{1: RoleTunnel})
	allAre(t, "changed", classes(r, 1, before, after), classify.IfTunnel)
	setRoles(t, r, map[uint32]Role{1: ""})
	allAre(t, "cleared", classes(r, 1, before, after), classify.IfUnknown)
	rename(t, r, 1, "ether1", t0.Add(3*time.Hour))
	allAre(t, "cleared, then renamed back", classes(r, 1, before, after, t0.Add(4*time.Hour)), classify.IfUnknown)
}

func TestARenameWhoseRoleWasNotSavedIsFinishedAtStart(t *testing.T) {
	s := openStore(t)
	f := &failingRoles{Persister: s}
	r, _ := Load(ctx, f)
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceSNMP, t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN})
	f.fail = 1
	if _, err := r.SetName(ctx, exp, 1, "Fiber", SourceUser, t0.Add(time.Hour)); err == nil {
		t.Fatal("the failure isn't reported")
	}
	if got := r.RoleAt(exp, 1, t0.Add(2*time.Hour)); got != classify.IfWAN {
		t.Errorf("until it is saved: %v", got)
	}
	r2, err := Load(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := r2.RoleAt(exp, 1, t0.Add(2*time.Hour)); got != classify.IfWAN {
		t.Errorf("after a restart: %v", got)
	}
}

func TestARenameToANameInUseLeavesRolesWithTheirNames(t *testing.T) {
	r, _ := Load(ctx, nil)
	_, _ = r.SetName(ctx, exp, 1, "wan", SourceUser, t0)
	_, _ = r.SetName(ctx, exp, 2, "lan", SourceUser, t0)
	setRoles(t, r, map[uint32]Role{1: RoleWAN})
	// The numbers were swapped by a reboot, and the user swaps the names to match.
	rename(t, r, 1, "lan", t0.Add(time.Hour))
	rename(t, r, 2, "wan", t0.Add(time.Hour))
	if r.RoleOf(exp, 1) != "" || r.RoleOf(exp, 2) != RoleWAN {
		t.Errorf("after the swap: 1 is %q, 2 is %q", r.RoleOf(exp, 1), r.RoleOf(exp, 2))
	}
}
