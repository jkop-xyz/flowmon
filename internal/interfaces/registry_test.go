package interfaces

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

var (
	ctx = context.Background()
	exp = netip.MustParseAddr("192.168.88.1")
	t0  = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
)

func openStore(t *testing.T) *storetest.Stores {
	t.Helper()
	s, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMappingsHaveValidityRanges(t *testing.T) {
	s := openStore(t)
	r, _ := Load(ctx, s)
	if ok, err := r.SetName(ctx, exp, 3, "pppoe-out1", SourceSNMP, t0); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	// After a PPPoE reconnect the interface comes back with a new number.
	_, _ = r.SetName(ctx, exp, 3, "ether5", SourceSNMP, t0.Add(time.Hour))
	_, _ = r.SetName(ctx, exp, 7, "pppoe-out1", SourceSNMP, t0.Add(time.Hour))

	if err := r.SetRoles(ctx, exp, map[string]Role{"pppoe-out1": RoleWAN, "ether5": RoleLAN}, nil); err != nil {
		t.Fatal(err)
	}
	check := func(what string, r *Registry) {
		for _, c := range []struct {
			idx  uint32
			at   time.Time
			want classify.InterfaceRole
		}{
			{3, t0.Add(30 * time.Minute), classify.IfWAN},
			{3, t0.Add(2 * time.Hour), classify.IfLAN},
			{7, t0.Add(2 * time.Hour), classify.IfWAN},
			{3, t0.Add(-time.Hour), classify.IfWAN}, // before the first mapping: the earliest name
		} {
			if got := r.RoleAt(exp, c.idx, c.at); got != c.want {
				t.Errorf("%s: index %d at %v: %v, want %v", what, c.idx, c.at, got, c.want)
			}
		}
	}
	check("live", r)
	if ch := r.Changes(exp, t0.Add(2*time.Hour)); len(ch) != 1 || ch[0].OldName != "pppoe-out1" || ch[0].NewName != "ether5" {
		t.Errorf("changes %+v", ch)
	}

	// Everything survives a restart.
	r2, err := Load(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	check("after reload", r2)
	if cur := r2.Current(exp); len(cur) != 2 || cur[0].Name != "ether5" || cur[1].Name != "pppoe-out1" {
		t.Errorf("current %+v", cur)
	}
}

func TestUserNamesWinOverReportedOnes(t *testing.T) {
	r, _ := Load(ctx, nil)
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceOptions, t0)
	if ok, _ := r.SetName(ctx, exp, 1, "WAN uplink", SourceUser, t0.Add(time.Minute)); !ok {
		t.Fatal("the user can rename")
	}
	if ch := r.Changes(exp, t0.Add(time.Hour)); len(ch) != 0 {
		t.Errorf("the user's own rename is a change: %+v", ch)
	}
	if ok, _ := r.SetName(ctx, exp, 1, "ether1", SourceSNMP, t0.Add(2*time.Minute)); ok {
		t.Error("SNMP must not override a name the user set")
	}
	// SNMP's first report, and the Options Template saying what it said before the rename: no news.
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceOptions, t0.Add(2*time.Minute))
	if ch := r.Changes(exp, t0.Add(time.Hour)); len(ch) != 0 {
		t.Errorf("the Exporter's unchanged name is a change: %+v", ch)
	}
	// Another Interface takes the number: the Exporter's name for it changes, and that is news.
	_, _ = r.SetName(ctx, exp, 1, "ether9", SourceSNMP, t0.Add(3*time.Minute))
	ch := r.Changes(exp, t0.Add(time.Hour))
	if len(ch) != 1 || !ch[0].Conflict || ch[0].NewName != "ether9" || ch[0].OldName != "WAN uplink" {
		t.Errorf("changes %+v", ch)
	}
	if _, err := r.SetName(ctx, exp, 1, "", SourceUser, t0); err != ErrBadName {
		t.Errorf("empty name: %v", err)
	}
}

func TestRenumberingIsAConflictFromAnySourcesFirstReport(t *testing.T) {
	// The Options Template named the Interface; SNMP has never reported it.
	r, _ := Load(ctx, nil)
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceOptions, t0)
	_, _ = r.SetName(ctx, exp, 1, "WAN uplink", SourceUser, t0.Add(time.Minute))
	// The number now belongs to another Interface, and SNMP's first report says so.
	_, _ = r.SetName(ctx, exp, 1, "ether9", SourceSNMP, t0.Add(2*time.Minute))
	ch := r.Changes(exp, t0.Add(time.Hour))
	if len(ch) != 1 || !ch[0].Conflict || ch[0].NewName != "ether9" {
		t.Errorf("changes %+v", ch)
	}
}

func TestRenumberingAcrossARestartIsAConflict(t *testing.T) {
	s := openStore(t)
	r, _ := Load(ctx, s)
	_, _ = r.SetName(ctx, exp, 1, "WAN uplink", SourceUser, t0)
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceSNMP, t0.Add(time.Minute))
	// The number was given to another Interface while flowmon was down.
	r2, err := Load(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = r2.SetName(ctx, exp, 1, "ether9", SourceSNMP, t0.Add(time.Hour))
	ch := r2.Changes(exp, t0.Add(2*time.Hour))
	if len(ch) != 1 || !ch[0].Conflict || ch[0].NewName != "ether9" {
		t.Errorf("changes %+v", ch)
	}
}

func TestRolesByName(t *testing.T) {
	s := openStore(t)
	r, _ := Load(ctx, s)
	_, _ = r.SetName(ctx, exp, 1, "ether1", SourceUser, t0)
	_, _ = r.SetName(ctx, exp, 2, "bridge", SourceUser, t0)
	if err := r.SetRoles(ctx, exp, map[string]Role{"ether1": RoleWAN, "bridge": RoleLAN, "wg0": RoleTunnel}, nil); err != nil {
		t.Fatal(err)
	}
	if got := r.RoleAt(exp, 1, t0.Add(time.Minute)); got != classify.IfWAN {
		t.Errorf("ether1: %v", got)
	}
	if got := r.RoleAt(exp, 0, t0); got != classify.IfSelf {
		t.Errorf("index 0: %v", got)
	}
	if got := r.RoleAt(exp, 9, t0); got != classify.IfUnknown {
		t.Errorf("unmapped: %v", got)
	}
	// The role follows the name, not the number: renumbering keeps it.
	_, _ = r.SetName(ctx, exp, 5, "ether1", SourceUser, t0.Add(time.Hour))
	_, _ = r.SetName(ctx, exp, 1, "ether9", SourceUser, t0.Add(time.Hour))
	if r.RoleAt(exp, 5, t0.Add(2*time.Hour)) != classify.IfWAN || r.RoleAt(exp, 1, t0.Add(2*time.Hour)) != classify.IfUnknown {
		t.Error("roles must follow the interface name")
	}
	if err := r.SetRoles(ctx, exp, map[string]Role{"x": "dmz"}, nil); err != ErrBadRole {
		t.Errorf("bad role: %v", err)
	}
	r2, _ := Load(ctx, s)
	if got := r2.Roles(exp); got["ether1"] != RoleWAN || got["wg0"] != RoleTunnel {
		t.Errorf("after reload %+v", got)
	}
}
