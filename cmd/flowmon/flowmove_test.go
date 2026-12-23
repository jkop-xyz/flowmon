package main

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	flowduckdb "github.com/jkop-xyz/flowmon/internal/flowdata/duckdb"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// The Flow Store's mover is built like the Log Store's, and its switch names the engines for
// the audit log, which lists the connections, which ask which engines the movers use. With
// the environment setting an engine and a connection saved before that, the list asks for
// that connection, and both movers must answer without a lock the switch holds.
func TestFlowDataSwitchWithAnEnvironmentSetEngineAndASavedConnectionDoesNotDeadlock(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	fake := storeengine.Engine{Name: "fakedb", Label: "FakeDB", Fields: []storeengine.Field{{Key: "host", Label: "Host", Type: storeengine.Text, Required: true}}}
	mem := &memConnections{}
	before, err := storeengine.NewConnections(storeengine.NewRegistry(fake), mem, box, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := before.Add(ctx, "Saved", "fakedb", storeengine.Values{"host": "192.0.2.9"}); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"FLOWMON_FAKEDB_HOST": "192.0.2.10"}
	conns, err := storeengine.NewConnections(storeengine.NewRegistry(fake), mem, box, func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	f, err := duckfile.Open(ctx, filepath.Join(dir, "state.duckdb"), duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ledger, err := flowstore.New(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	builtin, err := flowduckdb.New(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	// The saved connection stands in for ClickHouse with a second DuckDB file.
	open := func(ctx context.Context, id string) (*flowdata.Side, error) {
		if id == storemove.Builtin {
			return &flowdata.Side{Store: builtin}, nil
		}
		g, err := duckfile.Open(ctx, filepath.Join(dir, id+".duckdb"), duckfile.Options{MemoryLimit: "256MB", Threads: 2})
		if err != nil {
			return nil, err
		}
		s, err := flowduckdb.New(ctx, g)
		if err != nil {
			g.Close()
			return nil, err
		}
		return &flowdata.Side{Store: s, Closer: g.Close}, nil
	}
	active, _ := open(ctx, storemove.Builtin)
	router := flowdata.NewRouter(active, nil)
	now := time.Now().UTC()
	exporter := netip.MustParseAddr("192.0.2.1")
	local, peer := netip.MustParseAddr("192.168.88.10"), netip.MustParseAddr("198.51.100.1")
	one := flow.Flow{Exporter: exporter, Received: now, ExportTime: now, Start: now.Add(-time.Second), End: now, Src: local, Dst: peer, SrcPort: 40000, DstPort: 443,
		Protocol: 6, Bytes: 100, Packets: 1, Direction: flow.DirectionOutbound, Local: local, Peer: peer, LocalPort: 40000, PeerPort: 443, Fields: []byte{0}}
	if err := router.Write(ctx, []flow.Flow{one}); err != nil {
		t.Fatal(err)
	}
	m := newFlowMover(ledger, router, open, conns, &appstore.Holder{}, slog.Default(), t.TempDir(), nil)
	defer m.Close()
	conns.Guard(m.Uses)
	if err := m.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "fakedb"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		got := make(chan storemove.Phase, 1)
		go func() { got <- m.Status().Phase }()
		select {
		case p := <-got:
			if p == storemove.Switched {
				// The writes it holds are let go, too.
				if err := router.Write(ctx, []flow.Flow{one}); err != nil {
					t.Fatal(err)
				}
				days, err := router.Days(ctx, flowdata.TableFlows)
				if err != nil || len(days) != 1 {
					t.Fatalf("days %v, %v", days, err)
				}
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Status blocked: the mover is deadlocked")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("never switched: %+v", m.Status())
}

// With the engine Flow Data lives in down at start, the move is still resumed: the
// connection that holds Flow Data can't be removed, the status says where Flow Data is, and
// a move can't start and overwrite that.
func TestAFlowStoreWhoseEngineIsDownAtStartStillGuardsItsConnection(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	fake := storeengine.Engine{Name: "fakedb", Label: "FakeDB", Fields: []storeengine.Field{{Key: "host", Label: "Host", Type: storeengine.Text, Required: true}}}
	conns, err := storeengine.NewConnections(storeengine.NewRegistry(fake), &memConnections{}, box, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	c, err := conns.Add(ctx, "Saved", "fakedb", storeengine.Values{"host": "192.0.2.9"})
	if err != nil {
		t.Fatal(err)
	}
	f, err := duckfile.Open(ctx, filepath.Join(dir, "state.duckdb"), duckfile.Options{MemoryLimit: "256MB", Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ledger, err := flowstore.New(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	// Flow Data was moved to the connection before this start.
	if err := ledger.SaveMove(ctx, storemove.State{Store: "flows", Active: c.ID, Copied: map[time.Time]int64{}}); err != nil {
		t.Fatal(err)
	}
	down := func(context.Context, string) (*flowdata.Side, error) { return nil, errors.New("connection refused") }
	router := flowdata.NewRouter(&flowdata.Side{Store: flowdata.NewUnavailable(errors.New("connection refused"))}, nil)
	m := newFlowMover(ledger, router, down, conns, &appstore.Holder{}, slog.Default(), t.TempDir(), nil)
	defer m.Close()
	conns.Guard(m.Uses)
	if err := m.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if s := m.Status(); s.Active != c.ID {
		t.Errorf("status says Flow Data is on %q, not on the connection %q", s.Active, c.ID)
	}
	if err := conns.Delete(ctx, c.ID); !errors.Is(err, storeengine.ErrInUse) {
		t.Errorf("removing the connection that holds Flow Data: %v", err)
	}
	if err := m.Start(ctx, storemove.Builtin); !errors.Is(err, storemove.ErrSourceDown) {
		t.Errorf("starting a move from an engine that is down: %v", err)
	}
	if got, _ := storemove.ActiveID(ctx, ledger, "flows"); got != c.ID {
		t.Errorf("the ledger says Flow Data is on %q after the refused Start", got)
	}
}
