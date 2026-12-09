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
	"github.com/jkop-xyz/flowmon/internal/storemove"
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

// Flowmon 2.6.0 knows 29 state migrations and the release with log Rules (epic/logs) 30;
// both keep how far Domain Rollups are built in settings. Flow Data now keeps it in its
// own table, so either opening the file afterwards would count Domain Rollups from a stale
// setting. The state track moves past 30, which both refuse as newer than themselves.
func TestStateTrackIsAheadOfFlowmonBeforeTheSplit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	s := openAt(t, path)
	if v, err := s.SchemaVersion(ctx); err != nil || v <= 30 {
		t.Fatalf("state version %d, %v; a Flowmon from before the split opens a file at 30 or lower", v, err)
	}
	// What each does on opening the file: apply its migrations to the state track.
	for _, known := range []int{29, 30} {
		err := s.file.Migrate(ctx, "flow store", stateTable, 0, migrations[:known])
		if err == nil || !strings.Contains(err.Error(), "newer than this Flowmon") {
			t.Errorf("a Flowmon that knows %d opening the file: %v, want it to be refused as newer", known, err)
		}
	}
}

// Before reads_logs took state migration 30, epic/clickhouse had the Domain Rollups
// marker step at 30 and storage_connections at 31. A development file at that 31 runs
// only 32 now, which must still add reads_logs.
func TestFileWithTheOldNumberingGetsReadsLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	f, err := duckfile.Open(ctx, path, duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	old := append(append([]duckfile.Migration{}, migrations[:29]...), nothing,
		duckfile.Stmt(`CREATE TABLE IF NOT EXISTS storage_connections (id VARCHAR PRIMARY KEY, name VARCHAR NOT NULL, engine VARCHAR NOT NULL,
		settings VARCHAR NOT NULL, created TIMESTAMP NOT NULL)`))
	if err := f.Migrate(ctx, "flow store", stateTable, 0, old); err != nil {
		t.Fatal(err)
	}
	f.Close()
	s := openAt(t, path)
	if v, err := s.SchemaVersion(ctx); err != nil || v != len(migrations) {
		t.Fatalf("version %d, %v", v, err)
	}
	if _, err := s.SyncNotificationUsers(ctx, []NotificationUser{{ID: "u1", Username: "ann", ReadsLogs: true}}); err != nil {
		t.Fatal(err)
	}
	users, err := s.NotificationUsers(ctx)
	if err != nil || len(users) != 1 || !users[0].ReadsLogs {
		t.Errorf("reads_logs after the renumbering: %+v %v", users, err)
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

func TestStoreMoveState(t *testing.T) {
	s := open(t)
	st, err := s.Move(ctx, "logs")
	if err != nil || st.Active != storemove.Builtin || st.Target != "" || len(st.Copied) != 0 || !st.Started.IsZero() {
		t.Fatalf("a store that never moved: %+v %v", st, err)
	}
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	want := storemove.State{Store: "logs", Active: "duckdb", Target: "ab12", Paused: true, Started: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
		Copied: map[time.Time]int64{day: 5}}
	if err := s.SaveMove(ctx, want); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCopied(ctx, "logs", day.AddDate(0, 0, 1), 7); err != nil {
		t.Fatal(err)
	}
	got, err := s.Move(ctx, "logs")
	if err != nil || got.Target != "ab12" || !got.Paused || !got.Started.Equal(want.Started) || !got.Switched.IsZero() ||
		got.Copied[day] != 5 || got.Copied[day.AddDate(0, 0, 1)] != 7 || len(got.Copied) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	// Saving replaces the copied days: after the switch none are left.
	next := got
	next.Old, next.Active, next.Target, next.Paused, next.Switched, next.Copied = "duckdb", "ab12", "", false, time.Now().UTC(), nil
	if err := s.SaveMove(ctx, next); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Move(ctx, "logs")
	if got.Active != "ab12" || got.Old != "duckdb" || got.Target != "" || len(got.Copied) != 0 || got.Switched.IsZero() {
		t.Fatalf("%+v", got)
	}
	if other, _ := s.Move(ctx, "flows"); other.Active != storemove.Builtin {
		t.Fatalf("another store: %+v", other)
	}
}
