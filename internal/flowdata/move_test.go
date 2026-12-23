package flowdata_test

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	chflow "github.com/jkop-xyz/flowmon/internal/flowdata/clickhouse"
	duckflow "github.com/jkop-xyz/flowmon/internal/flowdata/duckdb"
	"github.com/jkop-xyz/flowmon/internal/series"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

type memLedger struct {
	mu sync.Mutex
	st storemove.State
}

func (l *memLedger) Move(_ context.Context, store string) (storemove.State, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.st.Store == "" {
		return storemove.State{Store: store, Active: storemove.Builtin, Copied: map[time.Time]int64{}}, nil
	}
	c := l.st
	c.Copied = map[time.Time]int64{}
	for k, v := range l.st.Copied {
		c.Copied[k] = v
	}
	return c, nil
}
func (l *memLedger) SaveMove(_ context.Context, s storemove.State) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.st = s
	l.st.Copied = map[time.Time]int64{}
	for k, v := range s.Copied {
		l.st.Copied[k] = v
	}
	return nil
}
func (l *memLedger) SaveCopied(_ context.Context, _ string, d time.Time, n int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.st.Copied[d] = n
	return nil
}

// rig is Flow Data that moves between DuckDB files (and ClickHouse, when a server is
// there), with a reference store that every write is made to as well.
type rig struct {
	t        *testing.T
	dir      string
	ledger   *memLedger
	router   *flowdata.Router
	mover    *storemove.Mover
	ref      flowdata.Store
	failOpen atomic.Bool
	// chValues, when set, is the ClickHouse database the engine "ch" is.
	chValues storeengine.Values
	// ingested numbers the batches ingest has written, so a second run of it writes new
	// ones: a sample of the same interface and time is the same sample to ClickHouse.
	ingested int
}

var ctx = context.Background()

func (r *rig) open(ctx context.Context, id string) (*flowdata.Side, error) {
	if id == "ch" {
		s, err := chflow.Open(ctx, r.chValues)
		if err != nil {
			return nil, err
		}
		return &flowdata.Side{Store: s, Closer: s.Close}, nil
	}
	if id != storemove.Builtin && r.failOpen.Load() {
		return nil, errors.New("connection refused")
	}
	return openDuck(ctx, filepath.Join(r.dir, id+".duckdb"))
}

func openDuck(ctx context.Context, path string) (*flowdata.Side, error) {
	f, err := duckfile.Open(ctx, path, duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		return nil, err
	}
	s, err := duckflow.New(ctx, f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &flowdata.Side{Store: s, Closer: f.Close}, nil
}

func (r *rig) boot() {
	active, _ := storemove.ActiveID(ctx, r.ledger, "flows")
	side, err := r.open(ctx, active)
	if err != nil {
		skipIfServerBusy(r.t, err)
		r.t.Fatal(err)
	}
	r.router = flowdata.NewRouter(side, nil)
	r.mover = storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: r.router, Opener: r.open},
		Ledger:  r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := r.mover.Resume(ctx); err != nil {
		r.t.Fatal(err)
	}
}

// stop is a restart: the mover stops, the engines close, and boot opens them again.
func (r *rig) stop() {
	r.mover.Close()
	r.router.Close()
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, dir: t.TempDir(), ledger: &memLedger{}}
	ref, err := openDuck(ctx, filepath.Join(r.dir, "ref.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	r.ref = ref.Store
	t.Cleanup(func() { ref.Close() })
	r.boot()
	t.Cleanup(func() { r.mover.Close(); r.router.Close() })
	return r
}

func (r *rig) waitPhase(p storemove.Phase) storemove.Status {
	r.t.Helper()
	deadline := time.Now().Add(4 * time.Minute) // a move takes over a minute on a busy CI runner
	for time.Now().Before(deadline) {
		if s := r.mover.Status(); s.Phase == p {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("never reached %s: %+v", p, r.mover.Status())
	return storemove.Status{}
}

var (
	today    = time.Now().UTC().Truncate(24 * time.Hour)
	exporter = netip.MustParseAddr("192.0.2.1")
)

// aFlow is an Outbound Flow of Local Host 192.168.88.(10+i%20) to a documentation address
// that ended at end.
func aFlow(i int, end time.Time) flow.Flow {
	local := netip.MustParseAddr(fmt.Sprintf("192.168.88.%d", 10+i%20))
	peer := netip.MustParseAddr(fmt.Sprintf("198.51.100.%d", 1+i%50))
	f := flow.Flow{
		Exporter: exporter, Received: end, ExportTime: end, Start: end.Add(-time.Duration(i%90) * time.Second), End: end,
		Src: local, Dst: peer, SrcPort: uint16(40000 + i%1000), DstPort: 443, Protocol: 6, Bytes: uint64(1000 + i), Packets: 3,
		Direction: flow.DirectionOutbound, Local: local, Peer: peer, LocalPort: uint16(40000 + i%1000), PeerPort: 443,
		Fields: []byte{0}, PeerCountry: "US", PeerASN: uint32(64496 + i%5), PeerASNOrg: fmt.Sprintf("Org %d", i%5),
		LocalMAC: flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, byte(i % 20)},
	}
	if i%3 == 0 {
		f.Domain = fmt.Sprintf("host%d.example.com", i%7)
	}
	return f
}

// batch is what one write of every kind holds, around end.
type batch struct {
	flows   []flow.Flow
	dns     []flowdata.DNSQuery
	samples []series.InterfaceSample
	health  series.Health
	snmp    flowdata.SNMPHour
	seen    []flowdata.Seen
	hour    time.Time
}

func aBatch(seq int, end time.Time, flows int) batch {
	b := batch{hour: end.Truncate(time.Hour)}
	for i := 0; i < flows; i++ {
		b.flows = append(b.flows, aFlow(seq*flows+i, end.Add(-time.Duration(i)*time.Second)))
	}
	b.dns = []flowdata.DNSQuery{{Time: end, Source: "a1", Client: netip.MustParseAddr("192.168.88.20"), Name: "example.com", Registrable: "example.com",
		Type: "A", Status: "NOERROR", Answers: []netip.Addr{netip.MustParseAddr("198.51.100.7")}, Elapsed: 5 * time.Millisecond}}
	b.samples = []series.InterfaceSample{{Source: "sw1", IfIndex: uint32(1 + seq%3), At: end, Seconds: 60, InOctets: uint64(100 + seq), OutOctets: 10}}
	b.health = series.Health{Source: "ap", At: end.Truncate(time.Minute), Metrics: map[string]float64{"cpu": float64(seq % 100)}}
	b.snmp = flowdata.SNMPHour{Hour: end.Truncate(time.Hour), InOctets: uint64(5 + seq), OutOctets: 6, InPackets: 7, OutPackets: 8, Complete: true}
	b.seen = []flowdata.Seen{{MAC: "3c:5a:b4:00:00:01", Dimension: flowdata.SeenASN, Value: strconv.Itoa(64496 + seq%9), FirstSeen: end, LastSeen: end}}
	return b
}

// write makes every kind of write to s.
func (b batch) write(t testing.TB, s flowdata.Store) error {
	if err := s.Write(ctx, b.flows); err != nil {
		return err
	}
	if err := s.WriteDNS(ctx, b.dns); err != nil {
		return err
	}
	if err := s.WriteInterfaceSamples(ctx, b.samples); err != nil {
		return err
	}
	if err := s.WriteHealth(ctx, b.health); err != nil {
		return err
	}
	if err := s.AddSNMPDelta(ctx, exporter, "ether1", b.snmp); err != nil {
		return err
	}
	return s.RecordSeen(ctx, b.seen)
}

// fill writes days of history to the router and the reference, then builds what is built,
// so every Table has rows.
func (r *rig) fill(days, flowsPerDay int) {
	r.t.Helper()
	begin := today.AddDate(0, 0, -days-2)
	for _, s := range []flowdata.Store{r.router, r.ref} {
		if _, err := s.BuildDomainRollups(ctx, begin.Add(flowdata.DomainRollupDelay)); err != nil {
			r.t.Fatal(err)
		}
	}
	for d := days; d >= 1; d-- {
		for _, part := range []int{0, 1} {
			b := aBatch(d*10+part, today.AddDate(0, 0, -d).Add(time.Duration(6+part*8)*time.Hour), flowsPerDay/2)
			for _, s := range []flowdata.Store{r.router, r.ref} {
				if err := b.write(r.t, s); err != nil {
					r.t.Fatal(err)
				}
			}
		}
	}
	for _, s := range []flowdata.Store{r.router, r.ref} {
		if err := s.Compact(ctx); err != nil {
			r.t.Fatal(err)
		}
		if _, err := s.BuildDomainRollups(ctx, today); err != nil {
			r.t.Fatal(err)
		}
		if _, err := s.BuildTopRemote(ctx, today, 5*time.Minute); err != nil {
			r.t.Fatal(err)
		}
	}
}

// dump is every row of every Table, by Table and day, one text per row, sorted.
func dump(t testing.TB, s flowdata.Store) map[string][]string {
	t.Helper()
	if err := s.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, tb := range flowdata.Tables {
		days, err := s.Days(ctx, tb)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range days {
			var rows []string
			err := s.ExportDay(ctx, tb, d, func(b []flowdata.Row) error {
				for _, r := range b {
					rows = append(rows, rowText(r))
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) == 0 {
				continue
			}
			sort.Strings(rows)
			out[string(tb)+" "+d.Format("2006-01-02")] = rows
		}
	}
	for _, set := range flowdata.AllSets {
		var rows []string
		if err := s.ExportSet(ctx, set, func(b []flowdata.Row) error {
			for _, r := range b {
				rows = append(rows, rowText(r))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if set == flowdata.SetASNOwners {
			// Each engine stamps a name with the time it saw it.
			for i, r := range rows {
				rows[i] = r[:strings.LastIndex(r, "|")]
			}
		}
		sort.Strings(rows)
		out["set "+string(set)] = rows
	}
	return out
}

func rowText(r flowdata.Row) string {
	parts := make([]string, len(r))
	for i, v := range r {
		switch v := v.(type) {
		case float64:
			parts[i] = strconv.FormatFloat(math.Round(v*1e3)/1e3, 'f', 3, 64)
		case time.Time:
			parts[i] = v.UTC().Format(time.RFC3339Nano)
		case []byte:
			parts[i] = hex.EncodeToString(v)
		default:
			parts[i] = fmt.Sprint(v)
		}
	}
	return strings.Join(parts, "|")
}

// same reports a difference between two dumps.
func same(t testing.TB, what string, got, want map[string][]string) {
	t.Helper()
	keys := map[string]bool{}
	for k := range got {
		keys[k] = true
	}
	for k := range want {
		keys[k] = true
	}
	bad := 0
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range keys {
			if !yield(k) {
				return
			}
		}
	}) {
		g, w := got[k], want[k]
		if slices.Equal(g, w) {
			continue
		}
		if bad++; bad <= 5 {
			t.Errorf("%s: %s holds %d rows, want %d\n differing rows: %v", what, k, len(g), len(w), firstDifference(g, w))
		}
	}
	if bad > 5 {
		t.Errorf("%s: %d more tables differ", what, bad-5)
	}
}

// firstDifference is a few of the rows that are in one sorted list and not the other.
func firstDifference(got, want []string) []string {
	count := map[string]int{}
	for _, g := range got {
		count[g]++
	}
	for _, w := range want {
		count[w]--
	}
	var out []string
	for _, row := range slices.Sorted(func(yield func(string) bool) {
		for row := range count {
			if !yield(row) {
				return
			}
		}
	}) {
		switch n := count[row]; {
		case n > 0 && len(out) < 6:
			out = append(out, fmt.Sprintf("extra x%d: %.150s", n, row))
		case n < 0 && len(out) < 6:
			out = append(out, fmt.Sprintf("missing x%d: %.150s", -n, row))
		}
	}
	return out
}

// ingest writes live data to the router and the reference until stop is closed. mu lets
// the test restart the router between writes.
type ingest struct {
	r     *rig
	mu    sync.RWMutex
	stop  chan struct{}
	wg    sync.WaitGroup
	wrote atomic.Int64
	// failed is the write that failed, which finish reports.
	failed atomic.Pointer[error]
}

func (r *rig) startIngest(every time.Duration) *ingest {
	in := &ingest{r: r, stop: make(chan struct{})}
	in.wg.Add(1)
	go func() {
		defer in.wg.Done()
		for i := r.ingested; ; i++ {
			select {
			case <-in.stop:
				r.ingested = i
				return
			default:
			}
			// Mostly now, and a late one into yesterday, which the move already copied.
			end := time.Now().UTC()
			if i%5 == 4 {
				end = today.Add(-time.Hour - time.Duration(i)*time.Minute)
			}
			b := aBatch(1000+i, end, 20)
			in.mu.RLock()
			err := b.write(r.t, r.router)
			if err != nil {
				err = fmt.Errorf("writing to the router (%+v): %w", r.mover.Status(), err)
			}
			in.mu.RUnlock()
			if err == nil {
				if err = b.write(r.t, r.ref); err != nil {
					err = fmt.Errorf("writing to the reference: %w", err)
				}
			}
			if err != nil {
				// The shared test server refuses a query now and then when it is busy
				// (code 241). That leaves a batch half written to one side, which proves
				// nothing about the move.
				in.failed.Store(&err)
				return
			}
			in.wrote.Add(1)
			time.Sleep(every)
		}
	}()
	return in
}

// skipIfServerBusy skips the test when err is the shared test server refusing a query for
// lack of memory (ClickHouse code 241), which says nothing about the move. Nothing else
// skips: a difference between the engines never does.
func skipIfServerBusy(t testing.TB, err error) {
	t.Helper()
	var ex *ch.Exception
	if errors.As(err, &ex) && ex.Code == 241 {
		t.Skipf("the test server is out of memory: %v", err)
	}
}

func (in *ingest) finish() {
	close(in.stop)
	in.wg.Wait()
	if err := in.failed.Load(); err != nil {
		skipIfServerBusy(in.r.t, *err)
		in.r.t.Fatal(*err)
	}
}

// restart restarts the router between two writes.
func (in *ingest) restart() {
	in.mu.Lock()
	in.r.stop()
	in.r.boot()
	in.mu.Unlock()
}

func TestMoveWithIngestRunningAndRestarts(t *testing.T) {
	r := newRig(t)
	r.fill(6, 400)
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	in := r.startIngest(time.Millisecond)
	for i := 0; i < 2; i++ {
		time.Sleep(30 * time.Millisecond)
		in.restart()
	}
	r.waitPhase(storemove.Switched)
	time.Sleep(20 * time.Millisecond)
	in.finish()
	s := r.mover.Status()
	if s.Active != "other" || s.Old != storemove.Builtin {
		t.Fatalf("status %+v", s)
	}
	if in.wrote.Load() < 10 {
		t.Fatalf("only %d writes went on during the move", in.wrote.Load())
	}
	// Everything the reference holds, the new engine holds: nothing was lost or doubled,
	// and the Domain Rollups and Top Remote IPs the old engine had built came along.
	same(t, "the new engine against the reference", dump(t, r.router), dump(t, r.ref))
	if built, err := r.router.DomainRollupsBuilt(ctx); err != nil || built.IsZero() {
		t.Errorf("Domain Rollups counted through %v (%v) after the move", built, err)
	}
	r.stop()
	// The old copy took every write up to the switch, and is deleted only on request.
	old, err := openDuck(ctx, filepath.Join(r.dir, storemove.Builtin+".duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	days, _ := old.Days(ctx)
	if len(days) < 6 {
		t.Errorf("the old copy has %d days", len(days))
	}
	old.Close()
	r.boot()
	if _, err := r.mover.DeleteOld(ctx); err != nil {
		t.Fatal(err)
	}
	r.stop()
	again, err := openDuck(ctx, filepath.Join(r.dir, storemove.Builtin+".duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got, _ := again.Days(ctx); len(got) != 1 || !got[0].Equal(flowdata.SetsDay) {
		t.Errorf("the old copy still has %v after it was deleted", got)
	}
	if n, _ := again.Store.CountSet(ctx, flowdata.SetFirstSeen); n != 0 {
		t.Errorf("the old copy still has %d first-seen records", n)
	}
	r.boot()
}

func TestMoveToClickHouseAndBack(t *testing.T) {
	r := newRig(t)
	r.chValues = clickhousetest.NewDatabase(t)
	r.fill(8, 600)
	for _, target := range []string{"ch", storemove.Builtin} {
		if err := r.mover.Start(ctx, target); err != nil {
			t.Fatal(err)
		}
		in := r.startIngest(3 * time.Millisecond)
		for i := 0; i < 2; i++ {
			time.Sleep(60 * time.Millisecond)
			in.restart()
		}
		r.waitPhase(storemove.Switched)
		time.Sleep(20 * time.Millisecond)
		in.finish()
		same(t, "after moving to "+target, dump(t, r.router), dump(t, r.ref))
		if _, err := r.mover.DeleteOld(ctx); err != nil {
			t.Fatal(err)
		}
	}
	e, err := chflow.Open(ctx, r.chValues)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, tb := range flowdata.Tables {
		if days, _ := e.Days(ctx, tb); len(days) != 0 {
			t.Errorf("the old copy on ClickHouse still has %s days %v", tb, days)
		}
	}
	if n, _ := e.CountSet(ctx, flowdata.SetFirstSeen); n != 0 {
		t.Errorf("the old copy on ClickHouse still has %d first-seen records", n)
	}
}

// What a move pauses or refuses, the Router answers without touching either engine.
func TestAMoveRefusesWhatItCantFollowAndPausesTheBuilders(t *testing.T) {
	r := newRig(t)
	r.fill(3, 100)
	built, _ := r.router.DomainRollupsBuilt(ctx)
	started, release := r.holdFirstCopy()
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	<-started
	if !r.router.Moving() {
		t.Fatal("the move holds a copy but the Router isn't writing to both engines")
	}
	row := func(func([]flowdata.Row) error) error { return nil }
	if err := r.router.ReplaceDay(ctx, flowdata.TableFlows, today, row); !errors.Is(err, flowdata.ErrMoving) {
		t.Errorf("ReplaceDay during a move: %v", err)
	}
	if err := r.router.ImportDay(ctx, flowdata.TableFlows, today, row); !errors.Is(err, flowdata.ErrMoving) {
		t.Errorf("ImportDay during a move: %v", err)
	}
	if err := r.router.RebuildDomainRollups(ctx, exporter, today); !errors.Is(err, flowdata.ErrMoving) {
		t.Errorf("RebuildDomainRollups during a move: %v", err)
	}
	// Builders do nothing, so the marker stays where the copy takes it from.
	if n, err := r.router.BuildDomainRollups(ctx, today.Add(48*time.Hour)); n != 0 || err != nil {
		t.Errorf("BuildDomainRollups during a move: %d, %v", n, err)
	}
	if n, err := r.router.BuildTopRemote(ctx, today.Add(48*time.Hour), time.Minute); n != 0 || err != nil {
		t.Errorf("BuildTopRemote during a move: %d, %v", n, err)
	}
	if now, _ := r.router.DomainRollupsBuilt(ctx); !now.Equal(built) {
		t.Errorf("Domain Rollups were counted through %v during a move, from %v", now, built)
	}
	// A write doesn't wait for the copy that is held.
	done := make(chan error, 1)
	go func() { done <- aBatch(77, time.Now().UTC(), 5).write(t, r.router) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a write waits for a copy of a day")
	}
	// Cancelled, the move lets go: the builders and the rewrites work again.
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(release)
	}()
	if err := r.mover.Cancel(ctx); err != nil {
		t.Fatal(err)
	}
	if r.router.Moving() {
		t.Error("the Router still writes to the new engine after Cancel")
	}
	if err := r.router.ReplaceDay(ctx, flowdata.TableDNS, today.AddDate(0, 0, -400), row); err != nil {
		t.Errorf("ReplaceDay after Cancel: %v", err)
	}
	if _, err := r.router.BuildDomainRollups(ctx, today.Add(48*time.Hour)); err != nil {
		t.Error(err)
	}
	if now, _ := r.router.DomainRollupsBuilt(ctx); !now.After(built) {
		t.Errorf("Domain Rollups are still counted through %v after Cancel", now)
	}
}

// Which Table answers a window follows what the active engine still holds, before, during and
// after a move.
func TestAWindowOlderThanRawFlowsReadsRollupsThroughAMove(t *testing.T) {
	r := newRig(t)
	r.fill(3, 100)
	day := today.AddDate(0, 0, -2)
	from := day.Add(5*time.Hour + 30*time.Minute)
	check := func(when string, want flowdata.Source) {
		t.Helper()
		q := flowdata.BandwidthQuery{From: from, To: from.Add(time.Hour)}
		got, err := r.router.Bandwidth(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		all, err := r.ref.Bandwidth(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		sum := func(b flowdata.BandwidthResult) (n float64) {
			for _, p := range b.Points {
				n += p.OutboundBps * b.StepS
			}
			return n
		}
		if got.Source != want || sum(all) == 0 || math.Abs(sum(got)-sum(all)) > 1 {
			t.Errorf("%s: %.0f bits from %s, want %.0f from %s", when, sum(got), got.Source, sum(all), want)
		}
	}
	drop := func(tb flowdata.Table) {
		t.Helper()
		if ok, err := r.router.DropDay(ctx, tb, day); err != nil || !ok {
			t.Fatalf("dropping %s: %v, %v", tb, ok, err)
		}
	}
	check("before", flowdata.SourceRaw)
	started, release := r.holdFirstCopy()
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	<-started
	drop(flowdata.TableFlows)
	check("raw day dropped during the move", flowdata.SourceMinute)
	close(release)
	r.waitPhase(storemove.Switched)
	check("after the move", flowdata.SourceMinute)
	drop(flowdata.TableRollupMinute)
	check("minute day dropped after it", flowdata.SourceHour)
}

// holdFirstCopy makes the next move wait at its first copy, which is when the new engine is
// open and written to. started is closed once it does, and closing release lets it go on.
func (r *rig) holdFirstCopy() (started, release chan struct{}) {
	started, release = make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.mover.Close()
	r.router = flowdata.NewRouter(r.router.Active(), nil)
	r.mover = storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: r.router, Opener: func(ctx context.Context, id string) (*flowdata.Side, error) {
			s, err := r.open(ctx, id)
			if err != nil || id == storemove.Builtin {
				return s, err
			}
			return &flowdata.Side{Store: holdReplace{Store: s.Store, started: started, release: release, once: &once}, Closer: s.Closer}, nil
		}},
		Ledger: r.ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	return started, release
}

// holdReplace is an engine whose first ReplaceDay waits for release, as a slow copy does.
type holdReplace struct {
	flowdata.Store
	started chan struct{}
	release chan struct{}
	once    *sync.Once
}

func (h holdReplace) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	h.once.Do(func() {
		close(h.started)
		select {
		case <-h.release:
		case <-ctx.Done():
		}
	})
	return h.Store.ReplaceDay(ctx, t, day, rows)
}

// A new engine that fails every write must not stall the old one, and the move catches up.
func TestADeadNewEngineNeverStallsWrites(t *testing.T) {
	r := newRig(t)
	r.fill(3, 100)
	r.failOpen.Store(true)
	if err := r.mover.Start(ctx, "other"); err == nil {
		t.Fatal("the move started with a new engine that can't be opened")
	}
	if r.router.Moving() {
		t.Fatal("the Router writes to an engine that never opened")
	}
	if err := aBatch(5, time.Now().UTC(), 5).write(t, r.router); err != nil {
		t.Fatal(err)
	}
}

// Domain Rollups and Top Remote IPs of the old copy are not what the new engine builds from:
// a move back to an engine that still holds a stale copy takes the newer marker.
func TestMovingBackReplacesTheStaleOldCopy(t *testing.T) {
	r := newRig(t)
	r.fill(4, 200)
	if err := r.mover.Start(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(storemove.Switched)
	// The new engine builds further than the old copy did.
	later := today.Add(40 * time.Hour)
	if _, err := r.router.BuildDomainRollups(ctx, later); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ref.BuildDomainRollups(ctx, later); err != nil {
		t.Fatal(err)
	}
	if err := r.mover.Start(ctx, storemove.Builtin); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(storemove.Switched)
	got, _ := r.router.DomainRollupsBuilt(ctx)
	want, _ := r.ref.DomainRollupsBuilt(ctx)
	if !got.Equal(want) {
		t.Errorf("Domain Rollups are counted through %v after moving back, want %v: the stale marker of the old copy held it back", got, want)
	}
	same(t, "after moving back", dump(t, r.router), dump(t, r.ref))
}
