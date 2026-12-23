package clickhouse

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	duckflow "github.com/jkop-xyz/flowmon/internal/flowdata/duckdb"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

type revLedger struct {
	mu sync.Mutex
	st storemove.State
}

func copied(m map[time.Time]int64) map[time.Time]int64 {
	out := map[time.Time]int64{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (l *revLedger) Move(context.Context, string) (storemove.State, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.st.Active == "" {
		return storemove.State{Store: "flows", Active: storemove.Builtin, Copied: map[time.Time]int64{}}, nil
	}
	c := l.st
	c.Copied = copied(l.st.Copied)
	return c, nil
}
func (l *revLedger) SaveMove(_ context.Context, s storemove.State) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.st = s
	l.st.Copied = copied(s.Copied)
	return nil
}
func (l *revLedger) SaveCopied(_ context.Context, _ string, d time.Time, n int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.st.Copied == nil {
		l.st.Copied = map[time.Time]int64{}
	}
	l.st.Copied[d] = n
	return nil
}

// holdTop holds the first ReplaceDay of the newest day's hourly Top Remote IPs: every other
// Table of that day is replaced by then, and writes are being kept.
type holdTop struct {
	flowdata.Store
	day              time.Time
	started, release chan struct{}
	n                *atomic.Int32
}

func (h holdTop) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	if t == flowdata.TableTopRemoteHour && day.Equal(h.day) && h.n.Add(1) == 1 {
		close(h.started)
		<-h.release
	}
	return h.Store.ReplaceDay(ctx, t, day, rows)
}

func revFlows(seq int, end time.Time, n int) []flow.Flow {
	var out []flow.Flow
	for i := 0; i < n; i++ {
		j := seq*n + i
		local := netip.MustParseAddr(fmt.Sprintf("192.168.88.%d", 10+j%4))
		peer := netip.MustParseAddr(fmt.Sprintf("198.51.100.%d", 1+j%50))
		out = append(out, flow.Flow{Exporter: netip.MustParseAddr("192.0.2.1"), Received: end, ExportTime: end, Start: end.Add(-time.Second), End: end,
			Src: local, Dst: peer, SrcPort: uint16(40000 + j), DstPort: 443, Protocol: 6, Bytes: 1000, Packets: 3,
			Direction: flow.DirectionOutbound, Local: local, Peer: peer, LocalPort: uint16(40000 + j), PeerPort: 443,
			Fields: []byte{0}, PeerCountry: "US", PeerASN: 64496, PeerASNOrg: "Org",
			LocalMAC: flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, byte(10 + j%4)}})
	}
	return out
}

func revDuck(t *testing.T, name string) flowdata.Store {
	f, err := duckfile.Open(ctx, filepath.Join(t.TempDir(), name), duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	s, err := duckflow.New(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return s
}

func hourRows(t *testing.T, s flowdata.Store, day time.Time) []string {
	var out []string
	if err := s.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.ExportDay(ctx, flowdata.TableRollupHour, day, func(b []flowdata.Row) error {
		for _, r := range b {
			out = append(out, fmt.Sprint(r[0].(time.Time).UTC(), r[2], r[10], r[11], r[14]))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// A replayed Write whose hour Rollup insert fails after its raw Flows and minute Rollups
// landed, and is given up, leaves the counts equal, and the move switches.
func TestAHalfWrittenReplayIsCopiedAgainBeforeTheSwitch(t *testing.T) {
	old := retryWait
	retryWait = time.Millisecond
	t.Cleanup(func() { retryWait = old })
	today := time.Now().UTC().Truncate(24 * time.Hour)
	oldest, newest := today.AddDate(0, 0, -3), today.AddDate(0, 0, -1)
	active, ref := revDuck(t, "a.duckdb"), revDuck(t, "ref.duckdb")
	for d := 3; d >= 1; d-- {
		fs := revFlows(d, today.AddDate(0, 0, -d).Add(6*time.Hour+30*time.Minute), 40)
		for _, s := range []flowdata.Store{active, ref} {
			if err := s.Write(ctx, fs); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, s := range []flowdata.Store{active, ref} {
		if _, err := s.BuildTopRemote(ctx, today, 5*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	ch := open(t, clickhousetest.NewDatabase(t))
	var failing atomic.Bool
	var failures atomic.Int32
	ch.beforeInsert = func(table string) error {
		if failing.Load() && table == string(flowdata.TableRollupHour) {
			if failures.Add(1) >= insertTries {
				failing.Store(false)
			}
			return &clickhouse.Exception{Code: 47, Message: "injected"}
		}
		return nil
	}
	started, release := make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	router := flowdata.NewRouter(&flowdata.Side{Store: active}, nil)
	ledger := &revLedger{}
	mover := storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: router, Opener: func(ctx context.Context, id string) (*flowdata.Side, error) {
			if id == storemove.Builtin {
				return &flowdata.Side{Store: active}, nil
			}
			return &flowdata.Side{Store: holdTop{Store: ch, day: newest, started: started, release: release, n: &n}}, nil
		}},
		Ledger: ledger, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := mover.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mover.Close)
	if err := mover.Start(ctx, "ch"); err != nil {
		t.Fatal(err)
	}
	<-started
	// Kept while the newest day is copied: more Flows of the oldest day, same hour keys.
	late := revFlows(3, oldest.Add(6*time.Hour+40*time.Minute), 40)
	for _, s := range []flowdata.Store{router, ref} {
		if err := s.Write(ctx, late); err != nil {
			t.Fatal(err)
		}
	}
	failing.Store(true)
	close(release)
	deadline := time.Now().Add(60 * time.Second)
	for mover.Status().Phase != storemove.Switched {
		if time.Now().After(deadline) {
			t.Fatalf("never switched: %+v", mover.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("hour inserts failed %d times; status %+v", failures.Load(), mover.Status())
	got, want := hourRows(t, router, oldest), hourRows(t, ref, oldest)
	if !slices.Equal(got, want) {
		t.Errorf("hour Rollups of %s after the switch:\n got %v\nwant %v", oldest.Format("2006-01-02"), got, want)
	}
}

// A write that half landed on ClickHouse leaves the row counts equal. The comparison that
// decides the switch sees it in the sums.
func TestADayWithAHalfWrittenWriteDiffersBySums(t *testing.T) {
	old := retryWait
	retryWait = time.Millisecond
	t.Cleanup(func() { retryWait = old })
	today := time.Now().UTC().Truncate(24 * time.Hour)
	oldest := today.AddDate(0, 0, -3)
	duck := revDuck(t, "a.duckdb")
	ch := open(t, clickhousetest.NewDatabase(t))
	fs := revFlows(3, oldest.Add(6*time.Hour+30*time.Minute), 40)
	for _, s := range []flowdata.Store{duck, ch} {
		if err := s.Write(ctx, fs); err != nil {
			t.Fatal(err)
		}
	}
	a, b := &flowdata.Side{Store: duck}, &flowdata.Side{Store: ch}
	if got, err := a.Differ(ctx, b, []time.Time{oldest}); err != nil || len(got) != 0 {
		t.Fatalf("equal days differ: %v, %v", got, err)
	}
	var failing atomic.Bool
	ch.beforeInsert = func(table string) error {
		if failing.Load() && table == string(flowdata.TableRollupHour) {
			return fmt.Errorf("code: 241, injected")
		}
		return nil
	}
	late := revFlows(3, oldest.Add(6*time.Hour+40*time.Minute), 40)
	if err := duck.Write(ctx, late); err != nil {
		t.Fatal(err)
	}
	failing.Store(true)
	wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := ch.Write(wctx, late); err == nil {
		t.Fatal("the write was meant to fail")
	}
	failing.Store(false)
	// The raw Flows and the minute Rollups of the failed write landed, and the hour Rollup
	// keys exist: the counts agree.
	ca, _ := a.CountDays(ctx, []time.Time{oldest})
	cb, _ := b.CountDays(ctx, []time.Time{oldest})
	if ca[oldest] != cb[oldest] {
		t.Logf("counts already differ (%d, %d); the sums are checked all the same", ca[oldest], cb[oldest])
	}
	got, err := a.Differ(ctx, b, []time.Time{oldest, today.AddDate(0, 0, -2)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Equal(oldest) {
		t.Errorf("days that differ: %v, want only %v", got, oldest)
	}
}

// halfBuiltDomains is a database with Flows whose Domain Rollups are half stored: the minutes
// are in, the hours are not, and Flowmon has been started again since. It returns the time
// of the build that failed.
func halfBuiltDomains(t *testing.T) (*Store, time.Time) {
	old := retryWait
	retryWait = time.Millisecond
	t.Cleanup(func() { retryWait = old })
	v := clickhousetest.NewDatabase(t)
	s := open(t, v)
	at := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1).Add(6 * time.Hour)
	if _, err := s.BuildDomainRollups(ctx, at); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, revFlows(1, at, 40)); err != nil {
		t.Fatal(err)
	}
	s.beforeInsert = func(table string) error {
		if table == string(flowdata.TableDomainHour) {
			return &clickhouse.Exception{Code: 47, Message: "injected"}
		}
		return nil
	}
	failed := at.Add(10 * time.Minute)
	if _, err := s.BuildDomainRollups(ctx, failed); err == nil {
		t.Fatal("the build didn't fail")
	}
	if got := sentByDomains(t, s, flowdata.TableDomainMinute, at); got != 40_000 {
		t.Fatalf("minute Domain Rollups hold %v bytes after the failed build, want 40000", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return open(t, v), failed
}

func sentByDomains(t *testing.T, s flowdata.Store, tb flowdata.Table, day time.Time) (sent float64) {
	t.Helper()
	if err := s.ExportDay(ctx, tb, day, func(b []flowdata.Row) error {
		for _, r := range b {
			sent += r[6].(float64)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return sent
}

func wantDomains(t *testing.T, s flowdata.Store, day time.Time) {
	t.Helper()
	for _, tb := range []flowdata.Table{flowdata.TableDomainMinute, flowdata.TableDomainHour} {
		if got := sentByDomains(t, s, tb, day); got != 40_000 {
			t.Errorf("%s holds %v bytes, want 40000", tb, got)
		}
	}
}

func TestDomainRollupsHalfStoredBeforeARestartCountOnce(t *testing.T) {
	s, failed := halfBuiltDomains(t)
	if _, err := s.BuildDomainRollups(ctx, failed.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	wantDomains(t, s, failed)
}

// The new engine can't know which half it was given, so the old one finishes the chunk
// before it is copied.
func TestDomainRollupsHalfStoredBeforeAMoveCountOnce(t *testing.T) {
	s, failed := halfBuiltDomains(t)
	duck := revDuck(t, "new.duckdb")
	router := flowdata.NewRouter(&flowdata.Side{Store: s}, nil)
	mover := storemove.New("flows", storemove.Options{
		Subject: flowdata.MoveSubject{Router: router, Opener: func(context.Context, string) (*flowdata.Side, error) {
			return &flowdata.Side{Store: duck}, nil
		}},
		Ledger: &revLedger{}, Label: "Flow Store", Retry: 20 * time.Millisecond, CloseDelay: time.Millisecond,
	})
	if err := mover.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mover.Close)
	if err := mover.Start(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for mover.Status().Phase != storemove.Switched {
		if time.Now().After(deadline) {
			t.Fatalf("never switched: %+v", mover.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := router.BuildDomainRollups(ctx, failed.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	wantDomains(t, duck, failed)
}
