package flowstore

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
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
