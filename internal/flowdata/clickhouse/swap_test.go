package clickhouse

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// swapDayFlows is how many Flows the day of beginSwap holds, before the swap and after it.
const swapDayFlows = 10

func someFlows(first, n int) []flow.Flow {
	var fs []flow.Flow
	for i := range n {
		f := outbound(t0)
		f.SrcPort = uint16(first + i)
		fs = append(fs, f)
	}
	return fs
}

func rawRows(first, n int) flowdata.Rows {
	fs := someFlows(first, n)
	var rows []flowdata.Row
	for i := range fs {
		rows = append(rows, flowdata.FlowRow(&fs[i]))
	}
	return stream(rows...)
}

// beginSwap replaces a day of Flows of s, and comes back while the server waits for a mutation
// of that day before it swaps the new rows in.
func beginSwap(t *testing.T, s *Store, direct storeengine.Values) (cancel func(), ended chan error, mutated func() bool) {
	t.Helper()
	if err := s.Write(ctx, someFlows(0, swapDayFlows)); err != nil {
		t.Fatal(err)
	}
	mutated = clickhousetest.Busy(t, direct, "flows", "domain")
	c, cancel := context.WithCancel(ctx)
	ended = make(chan error, 1)
	go func() { ended <- s.ReplaceDay(c, flowdata.TableFlows, day, rawRows(100, swapDayFlows)) }()
	clickhousetest.AwaitSwap(t, direct)
	return cancel, ended, mutated
}

// wantFlows waits until the mutation is done and a late swap has had its chance.
func wantFlows(t *testing.T, s *Store, mutated func() bool, want int64) {
	t.Helper()
	for !mutated() {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	if n := count(t, s, flowdata.TableFlows); n != want {
		t.Errorf("the day holds %d Flows, want %d", n, want)
	}
}

func quickClaims(t *testing.T) {
	beat, stale := chconn.Beat, chconn.Stale
	chconn.Beat, chconn.Stale = 100*time.Millisecond, 500*time.Millisecond
	t.Cleanup(func() { chconn.Beat, chconn.Stale = beat, stale })
}

// Flowmon ended while the server still had a day to replace. The next start doesn't store
// Flows that the server would then replace too.
func TestOpenWaitsForTheSwapOfAnEarlierRun(t *testing.T) {
	limit(t, chconn.Cleanup, time.Second)
	quickClaims(t)
	v := clickhousetest.NewDatabase(t)
	proxy, via := clickhousetest.NewProxy(t, v)
	_, ended, mutated := beginSwap(t, open(t, via), v)
	proxy.Down()
	if err := <-ended; err == nil {
		t.Fatal("the swap got its answer")
	}
	s := open(t, v)
	if err := s.Write(ctx, someFlows(200, 5)); err != nil {
		t.Fatal(err)
	}
	wantFlows(t, s, mutated, swapDayFlows+5)
}

// An Open that has waited long enough fails and says why, and so does the next one until the
// server is done.
func TestOpenFailsWhileAnEarlierSwapGoesOn(t *testing.T) {
	quickClaims(t)
	v := clickhousetest.NewDatabase(t)
	proxy, via := clickhousetest.NewProxy(t, v)
	_, ended, mutated := beginSwap(t, open(t, via), v)
	proxy.Down()
	<-ended
	old := chconn.SwapWait
	chconn.SwapWait = 300 * time.Millisecond
	t.Cleanup(func() { chconn.SwapWait = old })
	for range 2 {
		if s, err := Open(ctx, v); err == nil {
			s.Close()
			t.Fatal("opened while the server still replaces a day")
		} else if !strings.Contains(err.Error(), "still changing database") {
			t.Fatal(err)
		}
		if mutated() {
			t.Fatal("the mutation ended too soon for this test")
		}
	}
	chconn.SwapWait = old
	open(t, v)
}

// The call that replaces a day ends before the server has done it. Flows written afterwards
// stay, and the day has the rows it was given or the ones it had.
func TestWritesWaitForASwapThatWasGivenUpOn(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	s := open(t, v)
	cancel, ended, mutated := beginSwap(t, s, v)
	cancel()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("the swap got its answer")
		}
	case <-time.After(2 * time.Second):
		t.Error("the call goes on after its context has ended")
	}
	short, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	if err := s.Write(short, someFlows(200, 1)); err == nil && !mutated() {
		t.Error("a write went into a day that is about to be replaced")
	}
	if err := s.Write(ctx, someFlows(201, 5)); err != nil {
		t.Fatal(err)
	}
	wantFlows(t, s, mutated, swapDayFlows+5)
}

// A statement of a call that was given up on can reach the server while the next call is at
// work. It changes nothing for that one.
func TestALateStatementLeavesTheNextCallAlone(t *testing.T) {
	for _, statement := range []string{"CREATE TABLE", "TRUNCATE TABLE", "INSERT INTO", "REPLACE PARTITION", "DROP TABLE"} {
		t.Run(statement, func(t *testing.T) {
			limit(t, chconn.Cleanup, 200*time.Millisecond)
			proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
			s := open(t, v)
			proxy.Late(statement, time.Second)
			c, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			_ = s.ReplaceDay(c, flowdata.TableFlows, day, rawRows(0, 3))
			cancel()
			proxy.Late("", 0)
			if err := s.ReplaceDay(ctx, flowdata.TableFlows, day, func(yield func([]flowdata.Row) error) error {
				err := rawRows(100, 10)(yield)
				time.Sleep(1500 * time.Millisecond)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if n := count(t, s, flowdata.TableFlows); n != 10 {
				t.Errorf("the day holds %d of 10 Flows", n)
			}
		})
	}
}

// The count of a day's DNS Names was given up on, and the server does it all the same while
// the next try counts them again. No name is counted twice.
func TestDNSNamesAreCountedOnceAfterACountWasGivenUpOn(t *testing.T) {
	limit(t, chconn.Cleanup, 200*time.Millisecond)
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	s := open(t, v)
	if err := s.WriteDNS(ctx, []flowdata.DNSQuery{{Time: t0, Source: "dns", Client: netip.MustParseAddr("192.168.88.2"), Name: "www.example.com", Registrable: "example.com", Type: "A", Status: "NOERROR"}}); err != nil {
		t.Fatal(err)
	}
	rows := stream(export(t, s, flowdata.TableDNS)...)
	proxy.Late("countIf(d.blocked)", time.Second)
	c, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if err := s.ReplaceDay(c, flowdata.TableDNS, day, rows); err == nil {
		t.Fatal("the count got its answer")
	}
	proxy.Late("", 0)
	if err := s.ReplaceDay(ctx, flowdata.TableDNS, day, rows); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	var n uint64
	if err := s.read.QueryRow(ctx, `SELECT sum(lookups) FROM `+s.qual(tblDNSNames)).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d lookups of a name that was looked up once: %v", n, err)
	}
}

// The rights docs/clickhouse.md names are enough to open, write, swap and wait for a swap.
func TestTheDocumentedRightsAreEnough(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	u := clickhousetest.NewUser(t, v, "test")
	conn := clickhousetest.Open(t, v)
	for _, q := range []string{
		`GRANT CREATE DATABASE, CREATE TABLE, INSERT, SELECT, ALTER, OPTIMIZE, TRUNCATE, DROP ON ` + v[chconn.Database] + `.* TO ` + u[chconn.User],
		`GRANT SELECT ON system.parts TO ` + u[chconn.User],
		`GRANT SELECT ON system.mutations TO ` + u[chconn.User],
		`GRANT SELECT ON system.processes TO ` + u[chconn.User],
	} {
		if err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s := open(t, u)
	for _, c := range longCalls(t, s) {
		if err := c.call(); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	key := dayKey{"flows", partitionID(day)}
	s.unsettled[key] = unsettledSwap{stmt: "ALTER TABLE x", stg: s.stagingName("flows")}
	if err := s.settle(ctx, key); err != nil {
		t.Error(err)
	}
}

// Flowmon 2.8.0 got by without system.processes. After an upgrade the error says what to run.
func TestOpenNamesTheGrantThatIsMissing(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	u := clickhousetest.NewUser(t, v, "test")
	conn := clickhousetest.Open(t, v)
	exec := func(q string) {
		t.Helper()
		if err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	name := u[chconn.User]
	exec(`GRANT ALL ON ` + v[chconn.Database] + `.* TO ` + name)
	exec(`GRANT SELECT ON system.parts, SELECT ON system.mutations TO ` + name)
	grant := `GRANT SELECT ON system.processes TO ` + name
	s, err := Open(ctx, u)
	if err == nil {
		s.Close()
		t.Fatal("it opened, and can't tell what an earlier run left running")
	}
	if !strings.Contains(err.Error(), grant) || strings.Contains(err.Error(), "system.parts") {
		t.Errorf("%v\ndoesn't name %q alone", err, grant)
	}
	exec(grant)
	open(t, u)
}

// The migration that fills DNS Names gave up on a server that went on with it. The next Open
// fills them again, once the server is done, so no lookup is counted twice.
func TestAFillOfDNSNamesLeftRunningIsWaitedFor(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	s := open(t, v)
	if err := s.WriteDNS(ctx, []flowdata.DNSQuery{{Time: day.Add(time.Hour), Client: netip.MustParseAddr("192.168.88.10"), Name: "www.example.com", Type: "A"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.write.Exec(ctx, `ALTER TABLE `+s.qual("flowdata_migrations")+` DELETE WHERE version >= 3 SETTINGS mutations_sync = 2`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	conn := clickhousetest.Open(t, v)
	names, dns := s.qual(tblDNSNames), s.table(specByTable[flowdata.TableDNS])
	filled := make(chan error, 1)
	go func() {
		filled <- conn.Exec(ctx, `INSERT INTO `+names+` `+dnsNamesSelect(dns, "sleepEachRow(3) = 0"))
	}()
	for n := uint64(0); n == 0; time.Sleep(5 * time.Millisecond) {
		if err := conn.QueryRow(ctx, `SELECT count() FROM system.processes WHERE query_kind = 'Insert' AND startsWith(query, ?)`, `INSERT INTO `+names).Scan(&n); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-filled:
			t.Fatalf("the fill has ended: %v", err)
		default:
		}
	}
	s = open(t, v)
	if err := <-filled; err != nil {
		t.Fatal(err)
	}
	var n uint64
	if err := s.read.QueryRow(ctx, `SELECT sum(lookups) FROM `+names).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d lookups of a name that was looked up once: %v", n, err)
	}
}

// A server refuses, by default, to drop a table or partition of over 50 GB. A day that large
// is still replaced and dropped, and Flows don't wait for a staging table that can't go.
func TestADayOfAnySizeIsReplacedAndDropped(t *testing.T) {
	v := userWith(t, clickhousetest.NewDatabase(t), "max_table_size_to_drop = 1, max_partition_size_to_drop = 1")
	s := open(t, v)
	if err := s.Write(ctx, someFlows(0, 10)); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceDay(ctx, flowdata.TableFlows, day, rawRows(100, 10)); err != nil {
		t.Fatal(err)
	}
	if len(s.leftover) > 0 {
		t.Errorf("staging tables stay behind: %v", s.leftover)
	}
	stage := func() string {
		t.Helper()
		stg, err := s.stage(ctx, "flows")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.write.Exec(ctx, `INSERT INTO `+stg+` SELECT * FROM `+s.qual("flows")); err != nil {
			t.Fatal(err)
		}
		return stg
	}
	s.unsettled[dayKey{"flows", partitionID(day)}] = unsettledSwap{stmt: "ALTER TABLE x", stg: stage()}
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.Write(short, someFlows(200, 5)); err != nil {
		t.Errorf("a write waits for a staging table that the server doesn't drop: %v", err)
	}
	if did, err := s.DropDay(ctx, flowdata.TableFlows, day); err != nil || !did {
		t.Errorf("the day is not dropped: %v %v", did, err)
	}
	stage() // left behind by a run that ended
	s.Close()
	open(t, v)
}

// Names given to a day's Flows while it is rewritten are on the new rows too, also when the
// swap took place but its answer was lost.
func TestARewriteWhoseSwapGotNoAnswerKeepsTheNames(t *testing.T) {
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	s := open(t, v)
	if err := s.Write(ctx, someFlows(0, 10)); err != nil {
		t.Fatal(err)
	}
	limit(t, chconn.Swap, 300*time.Millisecond)
	proxy.Slow("REPLACE PARTITION", time.Second)
	name := func(netip.Addr, netip.Addr, time.Time) string { return "example.com" }
	named := false
	err := s.RewriteDay(ctx, flowdata.TableFlows, day, flowdata.Rewrite{
		Rows: func(batch []flowdata.Row) ([]flowdata.Row, error) {
			if !named {
				named = true
				if n, err := s.FillDomains(ctx, t0.Add(-time.Hour), name); err != nil || n != 10 {
					t.Errorf("%d Flows named: %v", n, err)
				}
			}
			return batch, nil
		},
		Arrived: func(batch []flowdata.Row) []flowdata.Row { return batch },
	})
	if err == nil {
		t.Fatal("the swap got its answer")
	}
	var n uint64
	if err := s.read.QueryRow(ctx, `SELECT count() FROM `+s.qual("flows")+` WHERE domain = 'example.com'`).Scan(&n); err != nil || n != 10 {
		t.Errorf("%d of 10 Flows have their name: %v", n, err)
	}
}
