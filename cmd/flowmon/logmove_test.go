package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

type memConnections struct{ rows []storeengine.Row }

func (m *memConnections) StorageConnections(context.Context) ([]storeengine.Row, error) {
	return m.rows, nil
}
func (m *memConnections) PutStorageConnection(_ context.Context, r storeengine.Row) error {
	m.rows = append(m.rows, r)
	return nil
}
func (m *memConnections) DeleteStorageConnection(context.Context, string) error { return nil }

// The switch names the engines for the audit log, which lists the connections, which ask
// the mover what is in use. With the environment setting the engine and a connection saved
// before that, the list asks for that connection, and the mover must answer without a lock
// the switch holds: it once froze every write at the first move.
func TestSwitchWithAnEnvironmentSetEngineAndASavedConnectionDoesNotDeadlock(t *testing.T) {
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
	open := func(ctx context.Context, id string) (logstore.Engine, error) {
		e, err := logduckdb.Open(ctx, filepath.Join(dir, id+".duckdb"), logduckdb.Options{})
		if err != nil {
			return nil, err
		}
		return e, nil
	}
	active, _ := open(ctx, storemove.Builtin)
	router := logstore.NewRouter(active, nil)
	_ = router.Append(ctx, []logstore.LogLine{{Time: time.Now().UTC(), Source: "s", Severity: logstore.Info, Message: "x"}})
	m := newLogMover(ledger, router, open, conns, &appstore.Holder{}, slog.Default())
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
				if err := router.Append(ctx, []logstore.LogLine{{Time: time.Now().UTC(), Source: "s", Severity: logstore.Info, Message: "y"}}); err != nil {
					t.Fatal(err)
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
