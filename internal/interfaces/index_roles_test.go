package interfaces

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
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

// failingRoles makes the next SetInterfaceRoles calls fail, as a full disk would.
type failingRoles struct {
	Persister
	fail int
}

func (f *failingRoles) SetInterfaceRoles(ctx context.Context, exporter netip.Addr, byName map[string]string, byIndex map[uint32]string) error {
	if f.fail > 0 {
		f.fail--
		return errors.New("disk full")
	}
	return f.Persister.SetInterfaceRoles(ctx, exporter, byName, byIndex)
}

func TestARoleSurvivesAFoldThatFailed(t *testing.T) {
	s := openStore(t)
	flaky := &failingRoles{Persister: s}
	r, _ := Load(ctx, flaky)
	if err := r.SetRoles(ctx, exp, nil, map[uint32]Role{3: RoleWAN}); err != nil {
		t.Fatal(err)
	}
	flaky.fail = 1
	if _, err := r.SetName(ctx, exp, 3, "ether1", SourceUser, t0); err == nil {
		t.Fatal("the failed write should be reported")
	}
	// Until it is folded, the name takes the role its number held.
	if r.RoleOf(exp, 3) != RoleWAN || r.RoleAt(exp, 3, t0.Add(time.Minute)) != classify.IfWAN {
		t.Error("the WAN role is lost while the fold is pending")
	}
	// A restart folds it.
	r2, err := Load(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if r2.RoleAt(exp, 3, t0.Add(time.Minute)) != classify.IfWAN || r2.Roles(exp)["ether1"] != RoleWAN {
		t.Errorf("after a restart: %+v", r2.Roles(exp))
	}
	if byIndex, _ := s.InterfaceIndexRoles(ctx); len(byIndex[exp]) != 0 {
		t.Errorf("the role still waits on its number: %+v", byIndex)
	}
	// Folding again changes nothing.
	r3, _ := Load(ctx, s)
	if got := r3.Roles(exp); len(got) != 1 || got["ether1"] != RoleWAN {
		t.Errorf("after folding twice: %+v", got)
	}
}

func TestANameReportedAgainRetriesAFoldThatFailed(t *testing.T) {
	s := openStore(t)
	flaky := &failingRoles{Persister: s}
	r, _ := Load(ctx, flaky)
	_ = r.SetRoles(ctx, exp, nil, map[uint32]Role{3: RoleLAN})
	flaky.fail = 1
	_, _ = r.SetName(ctx, exp, 3, "ether1", SourceUser, t0)
	// The Exporter reports the same name again: no new mapping, but the role moves.
	if changed, err := r.SetName(ctx, exp, 3, "ether1", SourceUser, t0.Add(time.Minute)); changed || err != nil {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	if byIndex, _ := s.InterfaceIndexRoles(ctx); len(byIndex[exp]) != 0 {
		t.Errorf("the role still waits on its number: %+v", byIndex)
	}
	if got, _ := s.InterfaceRoles(ctx); got[exp]["ether1"] != string(RoleLAN) {
		t.Errorf("stored roles %+v", got)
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
