package clickhouse

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

var (
	t0  = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	day = t0.Truncate(24 * time.Hour)
	exp = netip.MustParseAddr("192.0.2.1")
)

func export(t *testing.T, s *Store, tb flowdata.Table) []flowdata.Row {
	t.Helper()
	var out []flowdata.Row
	if err := s.ExportDay(ctx, tb, day, func(b []flowdata.Row) error { out = append(out, b...); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func exportSet(t *testing.T, s *Store, set flowdata.Set) []flowdata.Row {
	t.Helper()
	var out []flowdata.Row
	if err := s.ExportSet(ctx, set, func(b []flowdata.Row) error { out = append(out, b...); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func stream(rs ...flowdata.Row) flowdata.Rows {
	return func(yield func([]flowdata.Row) error) error { return yield(rs) }
}

// A second Flowmon on the database is refused while the first lives, and the migrations
// refuse a schema newer than this Flowmon's.
func TestOneOwnerAndMigrations(t *testing.T) {
	beat, stale := chconn.Beat, chconn.Stale
	chconn.Beat, chconn.Stale = 200*time.Millisecond, time.Second
	t.Cleanup(func() { chconn.Beat, chconn.Stale = beat, stale })
	v := clickhousetest.NewDatabase(t)
	a := open(t, v)
	if _, err := Open(ctx, v); !errors.Is(err, ErrInUse) {
		t.Fatalf("a second Open: %v", err)
	}
	if n, err := a.SchemaVersion(ctx); err != nil || n != len(a.migrations()) {
		t.Fatalf("version %d %v", n, err)
	}
	a.Close()
	b := open(t, v) // reopening applies nothing again
	if err := b.write.Exec(ctx, `INSERT INTO `+b.qual("flowdata_migrations")+` (version, applied_at) VALUES (99, now64(6, 'UTC'))`); err != nil {
		t.Fatal(err)
	}
	b.Close()
	if _, err := Open(ctx, v); err == nil {
		t.Fatal("opened a database with a newer schema")
	}
}

// Reopening finds what was built: Top Remote IPs are not built again, and a Flow received
// after the build makes its period build again even though the memory of it is gone.
func TestTopRemoteBuildSurvivesARestart(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	s := open(t, v)
	mk := func(received time.Time) flow.Flow {
		f := flow.Flow{Exporter: exp, Received: received, ExportTime: received, Start: t0, End: t0, Src: netip.MustParseAddr("192.168.88.44"),
			Dst: netip.MustParseAddr("198.51.100.1"), Protocol: 6, Bytes: 10, Packets: 1, Direction: flow.DirectionOutbound,
			Local: netip.MustParseAddr("192.168.88.44"), Peer: netip.MustParseAddr("198.51.100.1"), Fields: []byte{0}}
		return f
	}
	if err := s.Write(ctx, []flow.Flow{mk(t0)}); err != nil {
		t.Fatal(err)
	}
	late := t0.Add(36 * time.Hour)
	if n, err := s.BuildTopRemote(ctx, late, time.Minute); err != nil || n == 0 {
		t.Fatalf("built %d %v", n, err)
	}
	s.Close()
	s = open(t, v)
	if n, err := s.BuildTopRemote(ctx, late, time.Minute); err != nil || n != 0 {
		t.Fatalf("after reopening built %d %v", n, err)
	}
	// Received after the build, which was "now": a late arrival.
	if err := s.Write(ctx, []flow.Flow{mk(time.Now().Add(time.Hour))}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open(t, v)
	if n, err := s.BuildTopRemote(ctx, late, time.Minute); err != nil || n == 0 {
		t.Fatalf("a late Flow after a restart built %d %v", n, err)
	}
}

func TestSetsMerge(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	later := t0.Add(time.Hour)
	if err := s.ImportSet(ctx, flowdata.SetASNOwners, stream(flowdata.Row{uint32(64496), "Old Name", t0}, flowdata.Row{uint32(64497), "Other", t0})); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportSet(ctx, flowdata.SetASNOwners, stream(flowdata.Row{uint32(64496), "New Name", later}, flowdata.Row{uint32(64497), "Stale", t0.Add(-time.Hour)})); err != nil {
		t.Fatal(err)
	}
	if got := s.ASNName(64496); got != "New Name" {
		t.Errorf("ASN Owner %q, want the later one", got)
	}
	if got := s.ASNName(64497); got != "Other" {
		t.Errorf("ASN Owner %q, want the one with the later update time", got)
	}
	if n, _ := s.CountSet(ctx, flowdata.SetASNOwners); n != 2 {
		t.Errorf("%d ASN Owners", n)
	}

	seen := func(first, last time.Time) flowdata.Row {
		return flowdata.Row{"02:00:5e:00:00:01", "asn", "64496", first, last}
	}
	if err := s.RecordSeen(ctx, []flowdata.Seen{{MAC: "02:00:5e:00:00:01", Dimension: flowdata.SeenASN, Value: "64496", FirstSeen: t0, LastSeen: t0}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportSet(ctx, flowdata.SetFirstSeen, stream(seen(t0.Add(-time.Hour), t0.Add(-time.Minute)))); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportSet(ctx, flowdata.SetFirstSeen, stream(seen(t0.Add(time.Minute), later))); err != nil {
		t.Fatal(err)
	}
	want := []flowdata.Row{seen(t0.Add(-time.Hour), later)}
	if got := exportSet(t, s, flowdata.SetFirstSeen); !reflect.DeepEqual(got, want) {
		t.Errorf("first-seen %v, want %v", got, want)
	}
	if n, _ := s.CountSet(ctx, flowdata.SetFirstSeen); n != 1 {
		t.Errorf("%d first-seen rows", n)
	}

	if err := s.setMarker(ctx, "k", "n"); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportSet(ctx, flowdata.SetMarkers, stream(flowdata.Row{"k", "m"}, flowdata.Row{"j", "new"})); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range exportSet(t, s, flowdata.SetMarkers) {
		got[r[0].(string)] = r[1].(string)
	}
	if !reflect.DeepEqual(got, map[string]string{"k": "n", "j": "new"}) {
		t.Errorf("markers %v: the later marker is kept, one the engine hasn't is taken", got)
	}
}

func TestSNMPHoursAndHealth(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	h := t0.Truncate(time.Hour)
	for _, d := range []flowdata.SNMPHour{{Hour: h, InOctets: 5, OutOctets: 6, InPackets: 7, OutPackets: 8, Complete: true}, {Hour: h, InOctets: 1, Complete: false}} {
		if err := s.AddSNMPDelta(ctx, exp, "ether1", d); err != nil {
			t.Fatal(err)
		}
	}
	want := []flowdata.Row{{"192.0.2.1", "ether1", h, uint64(6), uint64(6), uint64(7), uint64(8), false}}
	if got := export(t, s, flowdata.TableSNMPHour); !reflect.DeepEqual(got, want) {
		t.Errorf("SNMP hours %v, want %v: deltas add and an incomplete one makes the hour incomplete", got, want)
	}
	// An imported hour replaces the one the engine has.
	repl := flowdata.Row{"192.0.2.1", "ether1", h, uint64(100), uint64(0), uint64(0), uint64(0), true}
	if err := s.ImportDay(ctx, flowdata.TableSNMPHour, day, stream(repl)); err != nil {
		t.Fatal(err)
	}
	if got := export(t, s, flowdata.TableSNMPHour); !reflect.DeepEqual(got, []flowdata.Row{repl}) {
		t.Errorf("after import %v", got)
	}

	// A second poll in a minute is dropped; the hour keeps total, count, lowest and highest.
	for _, p := range []struct {
		at time.Time
		v  float64
	}{{t0, 10}, {t0.Add(time.Minute), 30}} {
		if err := s.WriteHealth(ctx, series.Health{Source: "ap", At: p.at, Metrics: map[string]float64{"cpu": p.v}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.WriteHealth(ctx, series.Health{Source: "ap", At: t0.Add(time.Second), Metrics: map[string]float64{"cpu": 99}}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountDay(ctx, flowdata.TableHealthMinute, day); n != 2 {
		t.Errorf("%d minute rows, want 2", n)
	}
	wantHour := []flowdata.Row{{h, "ap", "cpu", 40.0, uint32(2), 10.0, 30.0}}
	if got := export(t, s, flowdata.TableHealthHour); !reflect.DeepEqual(got, wantHour) {
		t.Errorf("hour %v, want %v", got, wantHour)
	}
}

// Domain Rollups of an Exporter are counted again after its Flows are rewritten.
func TestRebuildDomainRollups(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	f := flow.Flow{Exporter: exp, Received: t0, ExportTime: t0, Start: t0, End: t0, Src: netip.MustParseAddr("192.168.88.44"),
		Dst: netip.MustParseAddr("198.51.100.1"), Protocol: 6, Bytes: 10, Packets: 1, Direction: flow.DirectionOutbound,
		Local: netip.MustParseAddr("192.168.88.44"), Peer: netip.MustParseAddr("198.51.100.1"), Fields: []byte{0}, Domain: "a.example.com"}
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	before := export(t, s, flowdata.TableDomainHour)
	if err := s.RebuildDomainRollups(ctx, exp, day); err != nil {
		t.Fatal(err)
	}
	if after := export(t, s, flowdata.TableDomainHour); !reflect.DeepEqual(before, after) {
		t.Errorf("after the rebuild %v, before %v", after, before)
	}
}

// Migration 1 is frozen: a change to a table in specs must be a new migration, or fresh and
// upgraded databases would differ.
func TestMigrationOneIsFrozen(t *testing.T) {
	for _, sp := range specs {
		want := strings.ReplaceAll(sp.ddl("`{db}`."+sp.name), "\n", "\n")
		if !strings.Contains(migration1, want) {
			t.Errorf("table %s no longer matches migration 1:\n%s", sp.name, want)
		}
	}
}

// An insert sent again under its token, as a retry after a lost answer is, adds nothing.
func TestInsertTokenMakesRetriesHarmless(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	sp := specByTable[flowdata.TableRollupMinute]
	row := flowdata.Row{t0, "192.0.2.1", "192.168.88.44", false, uint8(1), "", uint32(0), "", uint8(6), uint16(443), 10.0, 0.0, 1.0, 0.0, uint64(1), 0.0, 0.0, ""}
	for range 3 {
		if err := s.insertToken(ctx, s.table(sp), sp, []flowdata.Row{row}, "batch/rollup_minute"); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := s.CountDay(ctx, flowdata.TableRollupMinute, day); n != 1 {
		t.Fatalf("%d rows", n)
	}
	var sum float64
	for _, r := range export(t, s, flowdata.TableRollupMinute) {
		sum += r[10].(float64)
	}
	if sum != 10 {
		t.Errorf("bytes %v after three sends of one insert", sum)
	}
	// Another batch is another token.
	if err := s.insertToken(ctx, s.table(sp), sp, []flowdata.Row{row}, "next/rollup_minute"); err != nil {
		t.Fatal(err)
	}
	sum = 0
	for _, r := range export(t, s, flowdata.TableRollupMinute) {
		sum += r[10].(float64)
	}
	if sum != 20 {
		t.Errorf("bytes %v, want 20", sum)
	}
}

// A chunk of Domain Rollups built again (its marker write failed after the rows went in)
// adds nothing twice.
func TestDomainChunkBuiltAgainCountsOnce(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, []flow.Flow{rflow(exp, t0, 10)}); err != nil {
		t.Fatal(err)
	}
	from := t0.Add(-5 * time.Minute)
	for range 2 {
		if _, err := s.buildDomainRollups(ctx, from, from.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	var tx float64
	for _, r := range export(t, s, flowdata.TableDomainHour) {
		tx += r[6].(float64)
	}
	if tx != 10 {
		t.Errorf("hour Domain Rollups hold %v bytes after building the chunk twice, want 10", tx)
	}
}

// An Exporter address with a zone and quotes is data, not SQL.
func TestRebuildDomainRollupsBindsTheExporter(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, []flow.Flow{rflow(exp, t0, 10)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	before := export(t, s, flowdata.TableDomainHour)
	evil, err := netip.ParseAddr("fe80::1%x' OR 1=1 OR exporter='y")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildDomainRollups(ctx, evil, day); err != nil {
		t.Fatal(err)
	}
	if after := export(t, s, flowdata.TableDomainHour); !reflect.DeepEqual(before, after) {
		t.Errorf("rebuilding for another Exporter changed the rows:\nbefore %v\nafter  %v", before, after)
	}
}

func rflow(e netip.Addr, at time.Time, bytes uint64) flow.Flow {
	return flow.Flow{Exporter: e, Received: at, ExportTime: at, Start: at, End: at, Src: netip.MustParseAddr("192.168.88.44"),
		Dst: netip.MustParseAddr("198.51.100.1"), Protocol: 6, Bytes: bytes, Packets: 1, Direction: flow.DirectionOutbound,
		Local: netip.MustParseAddr("192.168.88.44"), Peer: netip.MustParseAddr("198.51.100.1"), Fields: []byte{0}, Domain: "a.example.com"}
}

// Rebuilding an Exporter's Domain Rollups twice in a row, from Flows that did not change,
// leaves the same totals: the second insert is not taken for a repeat of the first just
// because the server has seen those rows before.
func TestRebuildDomainRollupsTwiceKeepsTheTotals(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, []flow.Flow{rflow(exp, t0, 10)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	total := func() (n float64) {
		for _, tb := range []flowdata.Table{flowdata.TableDomainMinute, flowdata.TableDomainHour} {
			for _, r := range export(t, s, tb) {
				n += r[6].(float64)
			}
		}
		return n
	}
	if got := total(); got != 20 {
		t.Fatalf("before: %v, want 20 (10 bytes in the minute and the hour table)", got)
	}
	for i := range 3 {
		if err := s.RebuildDomainRollups(ctx, exp, day); err != nil {
			t.Fatal(err)
		}
		if got := total(); got != 20 {
			t.Fatalf("after rebuild %d: %v, want 20", i+1, got)
		}
	}
}

// ImportDay adds, also rows a deduplicating table has just had.
func TestImportDayAddsTheSameRowsTwice(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	row := flowdata.FlowRow(func() *flow.Flow { f := rflow(exp, t0, 10); return &f }())
	for range 2 {
		if err := s.ImportDay(ctx, flowdata.TableFlows, day, stream(row)); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := s.CountDay(ctx, flowdata.TableFlows, day); n != 2 {
		t.Errorf("%d Flows after importing one twice, want 2", n)
	}
}

// A write waiting for a day that is being replaced stops waiting when its context ends.
func TestWriteWaitEndsWithTheContext(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	unlock, err := s.lockDays(ctx, dayKey{"flows", partitionID(t0)})
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = s.Write(cctx, []flow.Flow{rflow(exp, t0, 10)})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Errorf("Write returned %v after %v", err, time.Since(start))
	}
}

// A dropped day leaves Days at once. The server drops a partition by covering its parts with
// empty ones and removes those in the background; with remove_empty_parts off it keeps them,
// which a busy server does for a while too.
func TestADroppedDayLeavesDaysAtOnce(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if err := s.WriteInterfaceSamples(ctx, []series.InterfaceSample{{Source: "sw1", IfIndex: 1, At: t0, Seconds: 60, InOctets: 100}}); err != nil {
		t.Fatal(err)
	}
	tables := []flowdata.Table{flowdata.TableIfaceMinute, flowdata.TableIfaceHour}
	for _, tb := range tables {
		if err := s.write.Exec(ctx, `ALTER TABLE `+s.table(specByTable[tb])+` MODIFY SETTING remove_empty_parts = 0`); err != nil {
			t.Fatal(err)
		}
	}
	// Hour tables go with the last day of their month.
	monthEnd := time.Date(day.Year(), day.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	for _, tb := range tables {
		for _, d := range []time.Time{day, monthEnd} {
			if _, err := s.DropDay(ctx, tb, d); err != nil {
				t.Fatal(err)
			}
		}
		if days, err := s.Days(ctx, tb); err != nil || len(days) != 0 {
			t.Errorf("%s still lists %d days after the drop (%v)", tb, len(days), err)
		}
	}
}
