package flowstore

import (
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
)

// A file from before roles could be set by interface number holds its roles by name. They
// survive the migration that adds the by-number table, and the by-number roles start empty.
func TestRolesByNameSurviveTheIndexRolesMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	f, err := duckfile.Open(ctx, path, duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Migrate(ctx, "flow store", stateTable, 0, migrations[:33]); err != nil {
		t.Fatal(err)
	}
	router := netip.MustParseAddr("192.0.2.1")
	if _, err := f.DB().ExecContext(ctx, `INSERT INTO interface_roles VALUES (?, 'ether1', 'wan'), (?, 'bridge', 'lan')`, router.String(), router.String()); err != nil {
		t.Fatal(err)
	}
	f.Close()

	s := openAt(t, path)
	byName, err := s.InterfaceRoles(ctx)
	if err != nil || byName[router]["ether1"] != "wan" || byName[router]["bridge"] != "lan" {
		t.Fatalf("roles by name after the migration: %v %v", byName, err)
	}
	if byIndex, err := s.InterfaceIndexRoles(ctx); err != nil || len(byIndex) != 0 {
		t.Fatalf("roles by number: %v %v", byIndex, err)
	}
	if err := s.SetInterfaceRoles(ctx, router, map[string]string{"ether1": "wan"}, map[uint32]string{4: "lan"}); err != nil {
		t.Fatal(err)
	}
	byName, _ = s.InterfaceRoles(ctx)
	byIndex, _ := s.InterfaceIndexRoles(ctx)
	if len(byName[router]) != 1 || byIndex[router][4] != "lan" {
		t.Errorf("replaced both: %v %v", byName, byIndex)
	}
}
