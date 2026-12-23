package interfaces

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

func TestRoleOnAnInterfaceWithoutAName(t *testing.T) {
	s := openStore(t)
	r, _ := Load(ctx, s)
	// Roles set before a name exists wait on the number.
	if err := r.SetRoles(ctx, exp, nil, map[uint32]Role{3: RoleWAN, 4: RoleLAN}); err != nil {
		t.Fatal(err)
	}
	if r.RoleOf(exp, 3) != RoleWAN || r.RoleAt(exp, 3, t0) != classify.IfWAN {
		t.Error("an unnamed interface keeps the role set on its number")
	}
	if got := r.Roles(exp); got["interface 3"] != RoleWAN {
		t.Errorf("roles %+v", got)
	}
	// It survives a restart.
	r2, _ := Load(ctx, s)
	if r2.RoleOf(exp, 4) != RoleLAN {
		t.Error("the role by number is lost on restart")
	}
	// Naming the interface moves the role onto the name, so renumbering keeps it.
	if _, err := r2.SetName(ctx, exp, 3, "ether1", SourceUser, t0); err != nil {
		t.Fatal(err)
	}
	if r2.RoleOf(exp, 3) != RoleWAN || r2.Roles(exp)["ether1"] != RoleWAN || r2.RoleOf(exp, 4) != RoleLAN {
		t.Errorf("after naming: %+v", r2.Roles(exp))
	}
	r3, _ := Load(ctx, s)
	if r3.Roles(exp)["ether1"] != RoleWAN || r3.Roles(exp)["interface 3"] != "" {
		t.Errorf("after naming and a restart: %+v", r3.Roles(exp))
	}
	_, _ = r3.SetName(ctx, exp, 9, "ether1", SourceUser, t0.Add(time.Hour))
	if r3.RoleAt(exp, 9, t0.Add(2*time.Hour)) != classify.IfWAN {
		t.Error("the role follows the name to its new number")
	}
	// By number on a named interface lands on its name.
	if err := r3.SetRoles(ctx, exp, nil, map[uint32]Role{9: RoleTunnel}); err != nil {
		t.Fatal(err)
	}
	if got := r3.Roles(exp); got["ether1"] != RoleTunnel || len(got) != 1 {
		t.Errorf("roles %+v", got)
	}
	if err := r3.SetRoles(ctx, exp, nil, map[uint32]Role{9: "dmz"}); err != ErrBadRole {
		t.Errorf("bad role: %v", err)
	}
}

// failingNames makes the next ReplaceMapping calls fail, as a full disk would.
type failingNames struct {
	Persister
	fail int
}

func (f *failingNames) ReplaceMapping(ctx context.Context, m flowstore.MappingRecord, byName map[string]string, byIndex map[uint32]string) error {
	if f.fail > 0 {
		f.fail--
		return errors.New("disk full")
	}
	return f.Persister.ReplaceMapping(ctx, m, byName, byIndex)
}

// A name and the roles it moves are stored together: a write that failed changed nothing, and
// the next report of the name does all of it.
func TestANameThatCouldNotBeStoredChangesNothing(t *testing.T) {
	for _, source := range []string{SourceUser, SourceOptions} {
		s := openStore(t)
		flaky := &failingNames{Persister: s}
		r, _ := Load(ctx, flaky)
		setRoles(t, r, map[uint32]Role{3: RoleWAN})
		flaky.fail = 1
		if changed, err := r.SetName(ctx, exp, 3, "ether1", source, t0); changed || err == nil {
			t.Fatalf("changed %v, err %v; want the failure reported", changed, err)
		}
		bothWays(t, r, func(t *testing.T, r *Registry) {
			if got := r.Current(exp); len(got) != 0 || r.RoleOf(exp, 3) != RoleWAN {
				t.Errorf("after a write that failed: %+v, role %q", got, r.RoleOf(exp, 3))
			}
		})
		if changed, err := r.SetName(ctx, exp, 3, "ether1", source, t0.Add(time.Minute)); !changed || err != nil {
			t.Fatalf("reported again: changed %v, err %v", changed, err)
		}
		bothWays(t, r, func(t *testing.T, r *Registry) {
			if got := r.Roles(exp); len(got) != 1 || got["ether1"] != RoleWAN || r.RoleOf(exp, 3) != RoleWAN {
				t.Errorf("reported again: %+v", got)
			}
		})
	}
}

// Version 2.8.0 could stop between storing a name and moving the number's role onto it.
func TestARoleLeftOnANumberWithANameMovesOntoItAtStart(t *testing.T) {
	s := openStore(t)
	if err := s.ReplaceMapping(ctx, flowstore.MappingRecord{Exporter: exp, Index: 3, Name: "ether1", Source: SourceUser, ValidFrom: t0}, nil, map[uint32]string{3: "wan"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r, err := Load(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Roles(exp); len(got) != 1 || got["ether1"] != RoleWAN || r.RoleOf(exp, 3) != RoleWAN {
			t.Errorf("roles %+v", got)
		}
		if byIndex, _ := s.InterfaceIndexRoles(ctx); len(byIndex[exp]) != 0 {
			t.Errorf("the role still waits on its number: %+v", byIndex)
		}
	}
}

func TestANameKeepsItsOwnRoleWhenANumberFoldsOntoIt(t *testing.T) {
	s := openStore(t)
	r, _ := Load(ctx, s)
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceUser, t0)
	_ = r.SetRoles(ctx, exp, nil, map[uint32]Role{1: RoleWAN, 7: RoleLAN})
	// Number 7 gets the name that already has a role: the name's role stays.
	_, _ = r.SetName(ctx, exp, 7, "ether1", SourceUser, t0.Add(time.Minute))
	if got := r.Roles(exp); len(got) != 1 || got["ether1"] != RoleWAN {
		t.Errorf("roles %+v", got)
	}
}
