package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

var (
	ctx      = context.Background()
	exporter = netip.MustParseAddr("192.168.10.1")
	t0       = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
)

type (
	state  = flowstore.Store
	engine = Store
)

// stores is the state and the engine on one file, which most of these tests use as the
// one store they once were.
type stores struct {
	*state
	*engine
	file *duckfile.File
	cap  flowdata.Cap
}

func open(t *testing.T) *stores {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "flows.duckdb"))
}

func openAt(t *testing.T, path string) *stores {
	t.Helper()
	f, err := duckfile.Open(ctx, path, duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	st, err := flowstore.New(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return &stores{state: st, engine: e, file: f}
}

func mkFlow(dir flow.Direction, start, end time.Time, bytes uint64) flow.Flow {
	return flow.Flow{
		Exporter: exporter, Received: end, ExportTime: end, Start: start, End: end,
		Src: netip.MustParseAddr("192.168.10.44"), Dst: netip.MustParseAddr("1.1.1.1"),
		SrcPort: 50000, DstPort: 443, Protocol: 6, Bytes: bytes, Packets: 1,
		Direction: dir, Local: netip.MustParseAddr("192.168.10.44"), Peer: netip.MustParseAddr("1.1.1.1"),
		LocalPort: 50000, PeerPort: 443, Fields: []byte{0},
	}
}

func TestMigrationsAreIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	for i := 0; i < 2; i++ {
		s, err := openAt2(t, path)
		if err != nil {
			t.Fatal(err)
		}
		if v, err := s.SchemaVersion(ctx); err != nil || v != 33 {
			t.Errorf("open %d: state version %d, %v", i, v, err)
		}
		if v, err := s.file.Version(ctx, dataTable); err != nil || v != len(migrations) {
			t.Errorf("open %d: Flow Data version %d, %v", i, v, err)
		}
		s.Close()
	}
}

func TestDayTablesSplitByEndTime(t *testing.T) {
	s := open(t)
	midnight := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	err := s.Write(ctx, []flow.Flow{
		mkFlow(flow.DirectionOutbound, midnight.Add(-time.Minute), midnight.Add(-30*time.Second), 100),
		mkFlow(flow.DirectionOutbound, midnight.Add(-30*time.Second), midnight.Add(30*time.Second), 100),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.tablesFor(midnight.Add(-time.Hour), midnight.Add(time.Hour)); len(got) != 2 || got[0] != "flows_20261118" || got[1] != "flows_20261119" {
		t.Errorf("tables %v", got)
	}

	// Reopening finds the day tables again.
	path := s.file.Path()
	s.Close()
	s2, err := openAt2(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := s2.tablesFor(midnight.Add(-time.Hour), midnight.Add(time.Hour)); len(got) != 2 {
		t.Errorf("after reopen: %v", got)
	}
}

func TestStepFor(t *testing.T) {
	cases := map[time.Duration]time.Duration{
		15 * time.Minute:   10 * time.Second,
		time.Hour:          15 * time.Second,
		24 * time.Hour:     5 * time.Minute,
		7 * 24 * time.Hour: time.Hour,
	}
	for rng, want := range cases {
		if got := flowdata.StepFor(rng, 300); got != want {
			t.Errorf("flowdata.StepFor(%v) = %v, want %v", rng, got, want)
		}
	}
}

func TestExporterRecords(t *testing.T) {
	s := open(t)
	r := flowstore.ExporterRecord{Address: exporter, Status: "approved", Role: "edge", ClassificationMode: "address", Name: "MikroTik", DecidedAt: t0, DecidedBy: "admin"}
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

func TestSNMPStorage(t *testing.T) {
	s := open(t)
	if cfg, err := s.SNMPConfig(ctx, exporter); cfg != "" || err != nil {
		t.Errorf("none yet: %q %v", cfg, err)
	}
	_ = s.SetSNMPConfig(ctx, exporter, `{"version":"v3"}`)
	if cfg, _ := s.SNMPConfig(ctx, exporter); cfg != `{"version":"v3"}` {
		t.Errorf("%q", cfg)
	}
}

// A file from before Flow Data was split from the state has one migration track. It
// opens with none of the Flow Data migrations run again, and keeps its data. 2.6.0 left
// that track at 29; the release with log Rules (epic/logs) at 30, reads_logs.
func TestFileFromBeforeTheSplitOpensWithoutMigrating(t *testing.T) {
	for name, legacy := range map[string]int{"2.6.0": 29, "log Rules release": 30} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0, 100)}); err != nil {
				t.Fatal(err)
			}
			// The shape such a file has: only flowmon_migrations, at its version, no
			// storage connections, and the domain marker kept as a setting.
			qs := []string{
				`DROP TABLE flowdata_migrations`,
				`DROP TABLE flowdata_markers`,
				`DROP TABLE storage_connections`,
				fmt.Sprintf(`DELETE FROM flowmon_migrations WHERE version > %d`, legacy),
				`INSERT INTO settings VALUES ('domain_rollups_built', '2026-11-18T12:00:00Z')`,
			}
			if legacy < 30 {
				qs = append(qs, `ALTER TABLE notification_users DROP COLUMN reads_logs`)
			}
			for _, q := range qs {
				if _, err := s.db.ExecContext(ctx, q); err != nil {
					t.Fatal(q, err)
				}
			}
			path := s.file.Path()
			s.Close()
			r := openAt(t, path)
			if v, err := r.file.Version(ctx, dataTable); err != nil || v != len(migrations) {
				t.Errorf("Flow Data version %d, %v", v, err)
			}
			if v, _ := r.state.SchemaVersion(ctx); v != 33 {
				t.Errorf("state version %d, want 33, past what %s knows", v, name)
			}
			var applied int
			if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM flowdata_migrations WHERE version <= 29`).Scan(&applied); err != nil || applied != 29 {
				t.Errorf("baseline versions recorded: %d %v", applied, err)
			}
			built, err := r.DomainRollupsBuilt(ctx)
			if err != nil || !built.Equal(time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)) {
				t.Errorf("domain marker carried over: %v %v", built, err)
			}
			if _, err := r.state.NotificationUsers(ctx); err != nil {
				t.Errorf("notification users with reads_logs: %v", err)
			}
			if _, err := r.state.StorageConnections(ctx); err != nil {
				t.Errorf("storage connections: %v", err)
			}
			page, err := r.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), Limit: 10})
			if err != nil || page.Total != 1 {
				t.Errorf("flows after reopening: %d %v", page.Total, err)
			}
		})
	}
}

// The two tracks migrate one after the other. A crash between them, at either end, must
// leave a file the next start brings to the same schema, whichever track ran first.
func TestCrashBetweenMigrationTracksConverges(t *testing.T) {
	flowDataTables := `'flow_days','rollup_partitions','first_seen','health_minute','snmp_hours','flowdata_markers'`
	for name, preSplit := range map[string]bool{"new file": false, "file from 2.6.0": true} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "flows.duckdb")
			if preSplit {
				// What 2.6.0 left: one track, at 29, and the marker in settings.
				s := openAt(t, path)
				for _, q := range []string{
					`DROP TABLE flowdata_migrations`,
					`DROP TABLE flowdata_markers`,
					`DELETE FROM flowmon_migrations WHERE version > 29`,
					`INSERT INTO settings VALUES ('domain_rollups_built', '2026-11-18T12:00:00Z')`,
				} {
					if _, err := s.db.ExecContext(ctx, q); err != nil {
						t.Fatal(q, err)
					}
				}
				s.Close()
			}
			// The process dies after the state track and before Flow Data's.
			f, err := duckfile.Open(ctx, path, duckfile.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := flowstore.New(ctx, f); err != nil {
				t.Fatal(err)
			}
			f.Close()

			r, err := openAt2(t, path)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name IN (`+flowDataTables+`)`).Scan(&n); err != nil || n != 6 {
				t.Errorf("Flow Data tables after the restart: %d of 6, %v", n, err)
			}
			if v, err := r.file.Version(ctx, dataTable); err != nil || v != len(migrations) {
				t.Errorf("Flow Data version %d, %v", v, err)
			}
			if preSplit {
				if built, err := r.DomainRollupsBuilt(ctx); err != nil || !built.Equal(time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)) {
					t.Errorf("domain marker carried over: %v %v", built, err)
				}
			}
		})
	}
}

func prefix(s string) netip.Prefix {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p
	}
	a := netip.MustParseAddr(s)
	return netip.PrefixFrom(a, a.BitLen())
}
