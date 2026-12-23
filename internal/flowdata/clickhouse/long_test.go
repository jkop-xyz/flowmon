package clickhouse

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

func shortReads(t *testing.T) {
	old := chconn.ReadTimeout
	chconn.ReadTimeout = time.Second
	t.Cleanup(func() { chconn.ReadTimeout = old })
}

// longCall is a call that sends a statement which takes as long as its data does.
type longCall struct {
	name, statement string
	call            func() error
}

// longCalls lists one for every kind of such a statement, on a store it writes to first.
func longCalls(t *testing.T, s *Store) []longCall {
	oldQuiet := compactQuiet
	compactQuiet = 0
	t.Cleanup(func() { compactQuiet = oldQuiet })
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	f := outbound(t0)
	f.Domain, f.LocalMAC = "example.com", flow.MAC{2, 0, 0, 0, 0, 1}
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	discard := func([]flowdata.Row) error { return nil }
	name := func(netip.Addr, netip.Addr, time.Time) string { return "example.com" }
	unnamed := outbound(time.Now().Add(-time.Minute))
	return []longCall{
		{"export of a day", "WHERE _partition_id", func() error { return s.ExportDay(ctx, flowdata.TableFlows, day, discard) }},
		{"export of a Set", "GROUP BY mac, dimension, value", func() error { return s.ExportSet(ctx, flowdata.SetFirstSeen, discard) }},
		{"count of a day", "SELECT count() FROM", func() error { _, err := s.CountDay(ctx, flowdata.TableRollupHour, day); return err }},
		{"sums of a day", "SELECT toFloat64(sum(", func() error { _, err := s.SumDay(ctx, flowdata.TableFlows, day); return err }},
		{"newest arrival", "max(received)", func() error { _, err := s.NewestReceived(ctx); return err }},
		{"merge", "OPTIMIZE TABLE", func() error { return s.Compact(ctx) }},
		{"Domain Rollups", "SELECT exporter, ifNull(local_host", func() error { _, err := s.BuildDomainRollups(ctx, t0.Add(30*time.Minute)); return err }},
		{"Domain Rollups again", "DELETE FROM", func() error { return s.RebuildDomainRollups(ctx, exp, day) }},
		{"names", "UPDATE domain", func() error {
			if err := s.Write(ctx, []flow.Flow{unnamed}); err != nil {
				return err
			}
			_, err := s.FillDomains(ctx, unnamed.End.Add(-time.Minute), name)
			return err
		}},
		{"replaced day", "REPLACE PARTITION", func() error {
			return s.ReplaceDay(ctx, flowdata.TableRollupHour, day, func(func([]flowdata.Row) error) error { return nil })
		}},
		{"Top Remote IPs before a drop", "WITH", func() error { _, err := s.DropDay(ctx, flowdata.TableFlows, day); return err }},
		{"drop", "DROP PARTITION", func() error { _, err := s.DropDay(ctx, flowdata.TableRollupMinute, day); return err }},
	}
}

// Upkeep, exports and migrations may each have a statement that says nothing for longer than
// ReadTimeout. A page's read may not.
func TestLongStatementsOutliveTheReadTimeout(t *testing.T) {
	shortReads(t)
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	s := open(t, v)
	late := t0.Add(48 * time.Hour)
	for _, c := range longCalls(t, s) {
		t.Run(c.name, func(t *testing.T) {
			proxy.Slow(c.statement, 1200*time.Millisecond)
			defer proxy.Slow("", 0)
			began := time.Now()
			if err := c.call(); err != nil {
				t.Error(err)
			}
			if time.Since(began) < 1200*time.Millisecond {
				t.Errorf("no statement with %q was slow", c.statement)
			}
		})
	}
	t.Run("migration", func(t *testing.T) {
		if err := s.write.Exec(ctx, `DELETE FROM `+s.qual("flowdata_migrations")+` WHERE version = 3`); err != nil {
			t.Fatal(err)
		}
		s.Close()
		// With SELECT it is the fill alone, not Open's look for one that still runs.
		proxy.Slow("INSERT INTO "+s.qual(tblDNSNames)+" SELECT", 1200*time.Millisecond)
		defer proxy.Slow("", 0)
		began := time.Now()
		open(t, v)
		if took := time.Since(began); took < 1200*time.Millisecond {
			t.Errorf("opened after %s: the fill wasn't slow", took)
		}
	})
	t.Run("a page's read", func(t *testing.T) {
		s := open(t, v)
		proxy.Slow("SELECT", 5*time.Second)
		defer proxy.Slow("", 0)
		began := time.Now()
		if _, err := s.SNMPHours(ctx, exp, "ether1", t0, late); err == nil || time.Since(began) > 3*time.Second {
			t.Errorf("a page's read ended after %s: %v", time.Since(began), err)
		}
	})
}

// userWith is v with a user of its own that has settings.
func userWith(t *testing.T, v storeengine.Values, settings string) storeengine.Values {
	t.Helper()
	u := clickhousetest.NewUser(t, v, "test")
	conn := clickhousetest.Open(t, v)
	for _, q := range []string{
		`ALTER USER ` + u[chconn.User] + ` SETTINGS ` + settings,
		`GRANT CURRENT GRANTS ON *.* TO ` + u[chconn.User],
	} {
		if err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func smallExports(t *testing.T) {
	old := exportBatch
	exportBatch = 100
	t.Cleanup(func() { exportBatch = old })
}

// An export waits for as long as what it feeds is busy: past the client's time limit, and
// past the time the server gives a client that takes nothing.
func TestAnExportWaitsForItsConsumer(t *testing.T) {
	shortReads(t)
	smallExports(t)
	s := open(t, userWith(t, clickhousetest.NewDatabase(t), "send_timeout = 1, max_block_size = 100"))
	// More than the buffers on the way hold, so the server has to wait too.
	const flows, size = 6000, 10_000
	blob := make([]byte, flows*size)
	_, _ = rand.Read(blob)
	var fs []flow.Flow
	for i := range flows {
		f := outbound(t0)
		f.SrcPort, f.Fields = uint16(i), blob[i*size:(i+1)*size]
		fs = append(fs, f)
	}
	if err := s.Write(ctx, fs); err != nil {
		t.Fatal(err)
	}
	got := 0
	err := s.ExportDay(ctx, flowdata.TableFlows, day, func(b []flowdata.Row) error {
		if got == 0 {
			time.Sleep(4 * time.Second)
		}
		got += len(b)
		return nil
	})
	if err != nil || got != flows {
		t.Errorf("%d of %d rows, %v", got, flows, err)
	}
}

// busyDuck holds every ReplaceDay of a day until release is closed.
type busyDuck struct {
	flowdata.Store
	day     time.Time
	started func()
	release chan struct{}
}

func (b busyDuck) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	if day.Equal(b.day) {
		b.started()
		<-b.release
	}
	return b.Store.ReplaceDay(ctx, t, day, rows)
}

// A day whose Tables are each more than the client buffers moves from ClickHouse to DuckDB
// while Flows arrive, and a page can read ClickHouse while every export waits.
func TestABusyDayMovesBackToDuckDB(t *testing.T) {
	smallExports(t)
	s := open(t, userWith(t, clickhousetest.NewDatabase(t), "max_block_size = 100"))
	today := time.Now().UTC().Truncate(24 * time.Hour)
	yesterday := today.AddDate(0, 0, -1)
	const flows = 3000
	mk := func(i int, end time.Time) flow.Flow {
		f := revFlows(0, end, 1)[0]
		f.Local = netip.AddrFrom4([4]byte{192, 168, 88, byte(1 + i%250)})
		f.Peer = netip.AddrFrom4([4]byte{198, 51, 100, byte(i / 250)})
		f.Src, f.Dst, f.PeerPort, f.DstPort = f.Local, f.Peer, uint16(i%1000), uint16(i%1000)
		f.LocalMAC = flow.MAC{2, 0, 0, 0, byte(i / 250), byte(i % 250)}
		f.Domain = fmt.Sprintf("d%d.example.com", i)
		return f
	}
	if _, err := s.BuildDomainRollups(ctx, yesterday); err != nil {
		t.Fatal(err)
	}
	var fs []flow.Flow
	var qs []flowdata.DNSQuery
	for i := range flows {
		fs = append(fs, mk(i, yesterday.Add(time.Hour)))
		qs = append(qs, flowdata.DNSQuery{Time: yesterday.Add(time.Hour), Source: "dns", Client: fs[i].Local, Name: fs[i].Domain, Registrable: "example.com", Type: "A", Status: "NOERROR"})
	}
	if err := s.Write(ctx, fs); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteDNS(ctx, qs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildTopRemote(ctx, today, time.Minute); err != nil {
		t.Fatal(err)
	}
	if n, err := s.BuildDomainRollups(ctx, yesterday.Add(2*time.Hour)); err != nil || n != flows {
		t.Fatalf("Domain Rollups of %d Flows, %v", n, err)
	}
	var counters []flowdata.Row
	for i := range flows {
		n := uint64(1)
		counters = append(counters, flowdata.Row{yesterday.Add(time.Hour), "snmp", uint32(i), n, n, n, n, n, n, n, n, float64(60)})
	}
	for _, tb := range []flowdata.Table{flowdata.TableIfaceMinute, flowdata.TableIfaceHour} {
		if err := s.ImportDay(ctx, tb, yesterday, stream(counters...)); err != nil {
			t.Fatal(err)
		}
	}
	big := 0
	for _, tb := range flowdata.Tables {
		if n, err := s.CountDay(ctx, tb, yesterday); err != nil {
			t.Fatal(err)
		} else if n > 1000 {
			big++
		}
	}
	if big < 9 {
		t.Fatalf("only %d Tables have a day that outgrows the buffers", big)
	}

	duck := revDuck(t, "back.duckdb")
	waiting, release := make(chan struct{}), make(chan struct{})
	target := busyDuck{Store: duck, day: yesterday, started: sync.OnceFunc(func() { close(waiting) }), release: release}
	router := flowdata.NewRouter(&flowdata.Side{Store: s}, nil)
	mover := storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: router, Opener: func(_ context.Context, id string) (*flowdata.Side, error) {
			if id == storemove.Builtin {
				return &flowdata.Side{Store: target}, nil
			}
			return nil, errors.New("no such engine")
		}},
		Ledger: &revLedger{st: storemove.State{Store: "flows", Active: "ch"}}, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := mover.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mover.Close)
	if err := mover.Start(ctx, storemove.Builtin); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waiting:
	case <-time.After(20 * time.Second):
		t.Fatalf("no export of the day got going: %+v", mover.Status())
	}
	var written atomic.Int64
	written.Store(flows)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if err := router.Write(ctx, []flow.Flow{mk(i%flows, yesterday.Add(2*time.Hour))}); err != nil {
				t.Error(err)
				return
			}
			written.Add(1)
		}
	}()
	for range 5 {
		if _, err := router.Flows(ctx, flowdata.FlowQuery{From: yesterday, To: today, Limit: 10}); err != nil {
			t.Errorf("a page's read while the day is exported: %v", err)
		}
	}
	close(release)
	for deadline := time.Now().Add(40 * time.Second); mover.Status().Phase != storemove.Switched; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never switched: %+v", mover.Status())
		}
	}
	close(stop)
	<-stopped
	if err := duck.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := duck.CountDay(ctx, flowdata.TableFlows, yesterday); err != nil || n != written.Load() {
		t.Errorf("DuckDB has %d raw Flows of the day, want the %d written: %v", n, written.Load(), err)
	}
	for _, tb := range []flowdata.Table{flowdata.TableFlows, flowdata.TableRollupMinute, flowdata.TableRollupHour} {
		sums, err := duck.SumDay(ctx, tb, yesterday)
		if err != nil {
			t.Fatal(err)
		}
		total := sums[0]
		if tb != flowdata.TableFlows {
			total += sums[1] // received and sent
		}
		if want := float64(1000 * written.Load()); total != want {
			t.Errorf("%s: %v bytes on DuckDB, want %v", tb, total, want)
		}
	}
}

// limit sets how long statements of a kind may take.
func limit(t *testing.T, k chconn.Kind, d time.Duration) {
	old := chconn.Limits[k]
	chconn.Limits[k] = d
	t.Cleanup(func() { chconn.Limits[k] = old })
}

// A profile may cap max_execution_time below what Flowmon gives a long statement.
func TestAProfileMayCapTheExecutionTime(t *testing.T) {
	s := open(t, userWith(t, clickhousetest.NewDatabase(t), "max_execution_time = 600 MIN 0 MAX 3600"))
	for _, c := range longCalls(t, s) {
		if err := c.call(); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func unfinishedMutations(t *testing.T, s *Store, table string) (n uint64) {
	t.Helper()
	if err := s.read.QueryRow(ctx, `SELECT count() FROM system.mutations WHERE database = ? AND table = ? AND NOT is_done`, s.db, table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A Reprocess whose delete the server keeps waiting, as with a full disk, holds up nobody
// whose own context ends. Given up on, it leaves the Domain Rollups as they were, and works
// when it is started again.
func TestAReprocessWhoseDeleteWaitsHoldsNobodyUp(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	f := outbound(t0)
	f.Domain, f.LocalMAC = "example.com", flow.MAC{2, 0, 0, 0, 0, 1}
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.BuildDomainRollups(ctx, t0.Add(30*time.Minute)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	total := func() float64 {
		sums, err := s.SumDay(ctx, flowdata.TableDomainMinute, day)
		if err != nil {
			t.Fatal(err)
		}
		return sums[0] + sums[1]
	}
	before := total()
	tbl := s.table(specByTable[flowdata.TableDomainMinute])
	if err := s.write.Exec(ctx, `SYSTEM STOP MERGES `+tbl); err != nil {
		t.Fatal(err)
	}
	limit(t, chconn.Delete, 4*time.Second)
	rebuilt := make(chan error, 1)
	go func() { rebuilt <- s.RebuildDomainRollups(context.Background(), exp, day) }()
	for unfinishedMutations(t, s, "domain_minute") == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	stopping, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, err := s.buildDomainRollups(stopping, t0.Add(30*time.Minute), t0.Add(time.Hour)); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 2*time.Second {
		t.Errorf("the builder ended %s after its context: %v", time.Since(began), err)
	}
	if err := <-rebuilt; !errors.Is(err, chconn.ErrTooLong) {
		t.Fatalf("the rebuild ended with %v", err)
	}
	if err := s.write.Exec(ctx, `SYSTEM START MERGES `+tbl); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if got := total(); before == 0 || got != before {
		t.Errorf("%v bytes after a delete that was given up on, want %v", got, before)
	}
	if err := s.RebuildDomainRollups(ctx, exp, day); err != nil || total() != before {
		t.Errorf("%v bytes after another try, want %v: %v", total(), before, err)
	}
}

// Every delete that is followed by an insert may be given up on and repeated: the server
// applies one that ran late to the rows from before it only.
func TestADeleteThatRunsLateSparesNewRows(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	hour := t0.Truncate(time.Hour)
	if err := s.AddSNMPDelta(ctx, exp, "ether1", flowdata.SNMPHour{Hour: hour, InOctets: 5, Complete: true}); err != nil {
		t.Fatal(err)
	}
	sp := specByTable[flowdata.TableSNMPHour]
	if err := s.write.Exec(ctx, `SYSTEM STOP MERGES `+s.table(sp)); err != nil {
		t.Fatal(err)
	}
	limit(t, chconn.Delete, 300*time.Millisecond)
	row := flowdata.Row{exp.String(), "ether1", hour, uint64(7), uint64(0), uint64(0), uint64(0), true}
	rows := func(yield func([]flowdata.Row) error) error { return yield([]flowdata.Row{row}) }
	for range 2 {
		if err := s.ImportDay(ctx, flowdata.TableSNMPHour, day, rows); !errors.Is(err, chconn.ErrTooLong) {
			t.Fatalf("an import whose delete waits: %v", err)
		}
	}
	if err := s.insert(ctx, s.table(sp), sp, []flowdata.Row{row}); err != nil {
		t.Fatal(err)
	}
	if err := s.write.Exec(ctx, `SYSTEM START MERGES `+s.table(sp)); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); unfinishedMutations(t, s, sp.name) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the deletes never ran")
		}
	}
	got, err := s.SNMPHours(ctx, exp, "ether1", hour, hour.Add(time.Hour))
	if err != nil || len(got) != 1 || got[0].InOctets != 7 {
		t.Errorf("%+v, %v, want the row stored after the deletes were asked for", got, err)
	}
}

// Another Flowmon that takes the database over during a long rewrite keeps its day.
func TestADayIsNotSwappedAfterTheDatabaseIsLost(t *testing.T) {
	beat, stale := chconn.Beat, chconn.Stale
	chconn.Beat, chconn.Stale = 200*time.Millisecond, time.Second
	t.Cleanup(func() { chconn.Beat, chconn.Stale = beat, stale })
	s := open(t, clickhousetest.NewDatabase(t))
	if err := s.Write(ctx, []flow.Flow{outbound(t0)}); err != nil {
		t.Fatal(err)
	}
	lose := sync.OnceFunc(func() {
		if err := s.write.Exec(ctx, `INSERT INTO `+s.own.Table()+` (instance, claimed, beat, released) SELECT 'other', now64(6, 'UTC') - toIntervalSecond(60), now64(6, 'UTC') + toIntervalSecond(60), 0`); err != nil {
			t.Error(err)
		}
		for end := time.Now().Add(5 * time.Second); s.owned() == nil && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
	})
	err := s.RewriteDay(ctx, flowdata.TableFlows, day, flowdata.Rewrite{
		Rows:    func([]flowdata.Row) ([]flowdata.Row, error) { lose(); return nil, nil },
		Arrived: func(b []flowdata.Row) []flowdata.Row { return b },
	})
	if !errors.Is(err, ErrLostOwnership) {
		t.Errorf("the rewrite ended with %v", err)
	}
	if n, err := s.CountDay(ctx, flowdata.TableFlows, day); err != nil || n != 1 {
		t.Errorf("the day holds %d Flows, want 1: %v", n, err)
	}
	if err := s.dropPartition(ctx, dayKey{"flows", partitionID(day)}, "flows", partitionID(day)); !errors.Is(err, ErrLostOwnership) {
		t.Errorf("a drop ended with %v", err)
	}
}

// The second delete of a Reprocess is given up on. The table the first one cleared has been
// counted again.
func TestADeleteGivenUpOnLeavesNoOtherTableEmpty(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if _, err := s.BuildDomainRollups(ctx, t0); err != nil {
		t.Fatal(err)
	}
	f := outbound(t0)
	f.Domain, f.LocalMAC = "example.com", flow.MAC{2, 0, 0, 0, 0, 1}
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.BuildDomainRollups(ctx, t0.Add(30*time.Minute)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	limit(t, chconn.Delete, 2*time.Second)
	if err := s.write.Exec(ctx, `SYSTEM STOP MERGES `+s.qual("domain_hour")); err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildDomainRollups(ctx, exp, day); !errors.Is(err, chconn.ErrTooLong) {
		t.Fatalf("the rebuild ended with %v", err)
	}
	if err := s.write.Exec(ctx, `SYSTEM START MERGES `+s.qual("domain_hour")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	for _, tb := range []flowdata.Table{flowdata.TableDomainMinute, flowdata.TableDomainHour} {
		if sums, err := s.SumDay(ctx, tb, day); err != nil || sums[0]+sums[1] != 100 {
			t.Errorf("%s holds %v bytes of 100: %v", tb, sums, err)
		}
	}
}

// A Flow that began before the window is counted again from the window on.
func TestARebuildCountsAFlowThatBeganBeforeItsWindow(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	if _, err := s.BuildDomainRollups(ctx, day.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	f := outbound(day.Add(time.Minute))
	f.Start, f.Domain, f.LocalMAC = day.Add(-time.Minute), "example.com", flow.MAC{2, 0, 0, 0, 0, 1}
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildDomainRollups(ctx, exp, day); err != nil {
		t.Fatal(err)
	}
	for _, tb := range []flowdata.Table{flowdata.TableDomainMinute, flowdata.TableDomainHour} {
		for _, d := range []time.Time{day.AddDate(0, 0, -1), day} {
			if sums, err := s.SumDay(ctx, tb, d); err != nil || sums[0]+sums[1] != 50 {
				t.Errorf("%s of %s holds %v bytes of 50: %v", tb, d.Format("2006-01-02"), sums, err)
			}
		}
	}
}
