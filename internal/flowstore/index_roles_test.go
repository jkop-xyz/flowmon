package flowstore

import (
	"net/netip"
	"path/filepath"
	"testing"
	"time"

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

// A name and the roles that move with it are stored together: when the name can't be stored,
// the roles stay as they were.
func TestANameAndItsRolesAreStoredTogether(t *testing.T) {
	s := openAt(t, filepath.Join(t.TempDir(), "flows.duckdb"))
	router := netip.MustParseAddr("192.0.2.1")
	at := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	name := func(name, role string, at time.Time) error {
		return s.ReplaceMapping(ctx, MappingRecord{Exporter: router, Index: 1, Name: name, Source: "user", ValidFrom: at}, map[string]string{name: role}, nil)
	}
	if err := name("ether1", "wan", at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE interface_mappings RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	if err := name("Fiber", "lan", at.Add(time.Hour)); err == nil {
		t.Fatal("the name was stored without its table")
	}
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE away RENAME TO interface_mappings`); err != nil {
		t.Fatal(err)
	}
	check := func(names int, name, role string) {
		t.Helper()
		ms, err := s.InterfaceMappings(ctx)
		if err != nil || len(ms) != names || ms[names-1].Name != name || !ms[names-1].ValidTo.IsZero() {
			t.Errorf("names %+v, %v", ms, err)
		}
		roles, err := s.InterfaceRoles(ctx)
		if err != nil || len(roles[router]) != 1 || roles[router][name] != role {
			t.Errorf("roles %v, %v; want %s for %s", roles, err, role, name)
		}
	}
	check(1, "ether1", "wan")
	if err := name("Fiber", "lan", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	check(2, "Fiber", "lan")
}
