package interfaces

import (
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
