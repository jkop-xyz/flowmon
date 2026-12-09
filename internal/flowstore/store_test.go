package flowstore

import (
	"context"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
)

var (
	ctx      = context.Background()
	exporter = netip.MustParseAddr("192.168.88.1")
	t0       = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
)

func open(t *testing.T) *Store {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "flows.duckdb"))
}

func openAt(t *testing.T, path string) *Store {
	t.Helper()
	f, err := duckfile.Open(ctx, path, duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	s, err := New(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMigrationsAreIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	for i := 0; i < 2; i++ {
		s := openAt(t, path)
		v, err := s.SchemaVersion(ctx)
		if err != nil || v != len(migrations) {
			t.Errorf("open %d: version %d, %v", i, v, err)
		}
	}
}

// Flowmon 2.6.0 knows 29 state migrations and keeps how far Domain Rollups are built in
// settings. Flow Data now keeps it in its own table, so a 2.6.0 that opened the file
// afterwards would count Domain Rollups from a stale setting. The state track moves past
// 29, which 2.6.0 refuses as newer than itself.
func TestStateTrackIsAheadOfFlowmon260(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	s := openAt(t, path)
	if v, err := s.SchemaVersion(ctx); err != nil || v <= 29 {
		t.Fatalf("state version %d, %v; Flowmon 2.6.0 opens a file at 29 or lower", v, err)
	}
	// What 2.6.0 does on opening the file: apply its 29 migrations to the state track.
	err := s.file.Migrate(ctx, "flow store", stateTable, 0, migrations[:29])
	if err == nil || !strings.Contains(err.Error(), "newer than this Flowmon") {
		t.Errorf("2.6.0 opening the file: %v, want it to be refused as newer", err)
	}
}

func TestExporterRecords(t *testing.T) {
	s := open(t)
	r := ExporterRecord{Address: exporter, Status: "approved", Role: "edge", ClassificationMode: "address", Name: "MikroTik", DecidedAt: t0, DecidedBy: "admin"}
	if err := s.SaveExporterRecord(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Name = "hEX"
	if err := s.SaveExporterRecord(ctx, r); err != nil {
		t.Fatal(err)
	}
	got, err := s.ExporterRecords(ctx)
	if err != nil || len(got) != 1 || got[0] != r {
		t.Fatalf("%+v %v", got, err)
	}
	if err := s.DeleteExporterRecord(ctx, exporter); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ExporterRecords(ctx); len(got) != 0 {
		t.Errorf("after delete: %+v", got)
	}
}

func TestStorageConnections(t *testing.T) {
	s := open(t)
	want := storeengine.Row{ID: "ab12", Name: "Main", Engine: "clickhouse", Settings: `{"host":"192.0.2.5"}`, Created: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	if err := s.PutStorageConnection(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.StorageConnections(ctx)
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("%+v %v", got, err)
	}
	if err := s.DeleteStorageConnection(ctx, "ab12"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.StorageConnections(ctx); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}
