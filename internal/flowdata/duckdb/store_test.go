package duckdb

import (
	"context"
	"math"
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
		if v, err := s.SchemaVersion(ctx); err != nil || v != 30 {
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

func TestBandwidthSpreadsBytesOverDuration(t *testing.T) {
	s := open(t)
	// 60 s outbound Flow of 6,000,000 bytes: 100 kB/s, i.e. 800 kbit/s in every second.
	if err := s.Write(ctx, []flow.Flow{
		mkFlow(flow.DirectionOutbound, t0, t0.Add(60*time.Second), 6_000_000),
		mkFlow(flow.DirectionInbound, t0.Add(30*time.Second), t0.Add(30*time.Second), 1_000), // zero duration
		mkFlow(flow.DirectionTransit, t0, t0.Add(60*time.Second), 999_999),                   // never counted
	}); err != nil {
		t.Fatal(err)
	}

	res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0, To: t0.Add(2 * time.Minute), MaxPoints: 12})
	if err != nil {
		t.Fatal(err)
	}
	if res.Step != 10*time.Second || len(res.Points) != 12 {
		t.Fatalf("step %v, %d points", res.Step, len(res.Points))
	}
	var totalOut, totalIn float64
	for i, p := range res.Points {
		totalOut += p.OutboundBps * res.StepS / 8
		totalIn += p.InboundBps * res.StepS / 8
		if i < 6 && math.Abs(p.OutboundBps-800_000) > 1 {
			t.Errorf("bucket %d: %.0f bps, want 800000", i, p.OutboundBps)
		}
		if i >= 6 && p.OutboundBps != 0 {
			t.Errorf("bucket %d after the Flow ended: %.0f bps", i, p.OutboundBps)
		}
	}
	if math.Abs(totalOut-6_000_000) > 1 || math.Abs(totalIn-1_000) > 0.001 {
		t.Errorf("totals out %.1f in %.1f", totalOut, totalIn)
	}
	if res.Points[3].InboundBps == 0 {
		t.Error("the zero-duration Flow belongs in the bucket of its end time")
	}
}

func TestBandwidthClipsToRange(t *testing.T) {
	s := open(t)
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0.Add(100*time.Second), 1_000_000)}); err != nil {
		t.Fatal(err)
	}
	res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0.Add(50 * time.Second), To: t0.Add(60 * time.Second), MaxPoints: 1})
	if err != nil {
		t.Fatal(err)
	}
	// 10 of the 100 seconds fall in range: 100,000 bytes over 10 s.
	if len(res.Points) != 1 || math.Abs(res.Points[0].OutboundBps-80_000) > 1 {
		t.Errorf("points %+v", res.Points)
	}
}

func TestBandwidthExporterFilterAndEmpty(t *testing.T) {
	s := open(t)
	res, err := s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0, To: t0.Add(time.Hour)})
	if err != nil || len(res.Points) == 0 {
		t.Fatalf("empty store: %v %v", res, err)
	}
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0.Add(time.Second), 1000)}); err != nil {
		t.Fatal(err)
	}
	res, err = s.Bandwidth(ctx, flowdata.BandwidthQuery{From: t0, To: t0.Add(time.Minute), Exporter: netip.MustParseAddr("10.9.9.9")})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range res.Points {
		if p.OutboundBps != 0 {
			t.Error("another Exporter's traffic leaked through the filter")
		}
	}
}

func TestInvalidRanges(t *testing.T) {
	s := open(t)
	for _, q := range []flowdata.BandwidthQuery{{From: t0, To: t0}, {From: t0, To: t0.Add(800 * 24 * time.Hour)}} {
		if _, err := s.Bandwidth(ctx, q); err != flowdata.ErrInvalidRange {
			t.Errorf("%v → %v", q, err)
		}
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
	hour := t0.Truncate(time.Hour)
	_ = s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: hour, InOctets: 100, OutOctets: 10, InPackets: 2, OutPackets: 1, Complete: true})
	_ = s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: hour.Add(30 * time.Minute), InOctets: 50, Complete: true})
	_ = s.AddSNMPDelta(ctx, exporter, "ether1", flowdata.SNMPHour{Hour: hour.Add(time.Hour), InOctets: 7, Complete: false})
	hs, err := s.SNMPHours(ctx, exporter, "ether1", hour, hour.Add(2*time.Hour))
	if err != nil || len(hs) != 2 || hs[0].InOctets != 150 || !hs[0].Complete || hs[1].Complete {
		t.Errorf("%+v %v", hs, err)
	}

	f := mkFlow(flow.DirectionInbound, t0, t0, 4000)
	f.IngressInterface, f.EgressInterface = 1, 2
	g := mkFlow(flow.DirectionOutbound, t0, t0, 1000)
	g.IngressInterface, g.EgressInterface = 2, 1
	_ = s.Write(ctx, []flow.Flow{f, g})
	byHour, err := s.FlowBytesByInterface(ctx, exporter, 1, hour, hour.Add(time.Hour))
	if err != nil || byHour[hour].InBytes != 4000 || byHour[hour].OutBytes != 1000 {
		t.Errorf("%+v %v", byHour, err)
	}
}

// A file from before Flow Data was split from the state has one migration track, at the
// last version. It opens with none of the Flow Data migrations run again, and keeps its data.
func TestFileFromBeforeTheSplitOpensWithoutMigrating(t *testing.T) {
	s := open(t)
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0, 100)}); err != nil {
		t.Fatal(err)
	}
	// The shape a 2.6.0 file has: only flowmon_migrations, at version 29, and the domain
	// marker kept as a setting.
	for _, q := range []string{
		`DROP TABLE flowdata_migrations`,
		`DROP TABLE flowdata_markers`,
		`INSERT INTO settings VALUES ('domain_rollups_built', '2026-11-18T12:00:00Z')`,
	} {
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
	if v, _ := r.state.SchemaVersion(ctx); v != 30 {
		t.Errorf("state version %d, want 30, past what 2.6.0 knows", v)
	}
	var applied int
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM flowdata_migrations WHERE version <= 29`).Scan(&applied); err != nil || applied != 29 {
		t.Errorf("baseline versions recorded: %d %v", applied, err)
	}
	built, err := r.DomainRollupsBuilt(ctx)
	if err != nil || !built.Equal(time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("domain marker carried over: %v %v", built, err)
	}
	page, err := r.Flows(ctx, flowdata.FlowQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), Limit: 10})
	if err != nil || page.Total != 1 {
		t.Errorf("flows after reopening: %d %v", page.Total, err)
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
