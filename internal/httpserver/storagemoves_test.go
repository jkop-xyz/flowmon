package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storemove"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// memSide is a store's days held in memory.
type memSide struct {
	mu   sync.Mutex
	days map[time.Time]int64
}

func (m *memSide) Days(context.Context) ([]time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []time.Time
	for d := range m.days {
		out = append(out, d)
	}
	return out, nil
}
func (m *memSide) CountDay(_ context.Context, d time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.days[d], nil
}
func (m *memSide) DropDay(_ context.Context, d time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.days, d)
	return nil
}
func (m *memSide) Close() error { return nil }

type memSubject struct {
	// down makes Open fail, as a server that isn't answering.
	down atomic.Bool
	// hold, when set, keeps CopyDay waiting until it is closed or the move
	// stops, so a test can act on a move that is still copying.
	hold   chan struct{}
	mu     sync.Mutex
	active *memSide
	target *memSide
	sides  map[string]*memSide
}

func (s *memSubject) Open(_ context.Context, id string) (storemove.Side, error) {
	if s.down.Load() {
		return nil, errors.New("connection refused")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sides[id] == nil {
		s.sides[id] = &memSide{days: map[time.Time]int64{}}
	}
	return s.sides[id], nil
}
func (s *memSubject) Active() storemove.Side { s.mu.Lock(); defer s.mu.Unlock(); return s.active }
func (s *memSubject) CopyDay(ctx context.Context, from, to storemove.Side, day time.Time) (int64, error) {
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	n, _ := from.CountDay(context.Background(), day)
	t := to.(*memSide)
	t.mu.Lock()
	defer t.mu.Unlock()
	if n == 0 {
		delete(t.days, day)
	} else {
		t.days[day] = n
	}
	return n, nil
}
func (s *memSubject) BeginDual(_ context.Context, to storemove.Side, _ *storemove.Gate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.target = to.(*memSide)
	return nil
}
func (s *memSubject) Promote() storemove.Side {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.active
	s.active, s.target = s.target, nil
	return old
}
func (s *memSubject) CancelDual() { s.mu.Lock(); defer s.mu.Unlock(); s.target = nil }

func TestStorageMoves(t *testing.T) {
	dir := t.TempDir()
	fs, err := storetest.Open(context.Background(), filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	conns, _ := storeengine.NewConnections(storeengine.NewRegistry(clickhouse.Engine()), fs, box, func(string) (string, bool) { return "", false })
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := &memSide{days: map[time.Time]int64{day: 3, day.AddDate(0, 0, 1): 4}}
	subj := &memSubject{active: first, sides: map[string]*memSide{"duckdb": first}, hold: make(chan struct{})}
	mover := storemove.New("logs", storemove.Options{Subject: subj, Ledger: fs, Label: "Log Store", Retry: 10 * time.Millisecond, CloseDelay: time.Millisecond,
		Describe: func(id string) string { return "engine " + id }})
	defer mover.Close()
	conns.Guard(mover.Uses)
	s := newUsersServer(t, func(o *Options) { o.Storage, o.Moves = conns, []*storemove.Mover{mover} })
	c := s.admin
	if w := c.do("POST", "/api/auth/login", `{"username":"admin","password":"`+goodPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}

	w := c.do("POST", "/api/storage/connections", `{"name":"Main","engine":"clickhouse","values":{"host":"192.0.2.30"}}`)
	var added struct{ ID string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &added) != nil {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/flows", `{"target":"`+added.ID+`"}`); w.Code != http.StatusNotFound {
		t.Errorf("unknown store: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs", `{"target":"duckdb"}`); w.Code != http.StatusBadRequest {
		t.Errorf("moving to the engine it is on: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs/pause", ``); w.Code != http.StatusBadRequest {
		t.Errorf("pausing with no move: %d %s", w.Code, w.Body)
	}
	if w = c.do("DELETE", "/api/storage/moves/logs/old-copy", ``); w.Code != http.StatusBadRequest {
		t.Errorf("deleting an old copy that isn't there: %d %s", w.Code, w.Body)
	}
	// Paused before it copies anything, so the card can show the move.
	if w = c.do("POST", "/api/storage/moves/logs", `{"target":"`+added.ID+`"}`); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs/pause", ``); w.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs", `{"target":"`+added.ID+`"}`); w.Code != http.StatusBadRequest {
		t.Errorf("a second move: %d %s", w.Code, w.Body)
	}
	if w = c.do("DELETE", "/api/storage/connections/"+added.ID, ``); w.Code != http.StatusBadRequest {
		t.Errorf("removing the connection a move goes to: %d %s", w.Code, w.Body)
	}
	if w = c.do("GET", "/api/storage", ``); !strings.Contains(w.Body.String(), `"stores":[{"store":"logs","label":"Log Store","phase":"paused"`) {
		t.Errorf("list: %s", w.Body)
	}
	close(subj.hold)
	if w = c.do("POST", "/api/storage/moves/logs/resume", ``); w.Code != http.StatusOK {
		t.Fatalf("resume: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for mover.Status().Phase != storemove.Switched {
		if time.Now().After(deadline) {
			t.Fatalf("never switched: %+v", mover.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if w = c.do("GET", "/api/storage", ``); !strings.Contains(w.Body.String(), `"phase":"switched","active":"`+added.ID+`","old":"duckdb"`) {
		t.Errorf("after the switch: %s", w.Body)
	}
	if w = c.do("DELETE", "/api/storage/moves/logs/old-copy", ``); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"phase":"idle"`) {
		t.Fatalf("delete old copy: %d %s", w.Code, w.Body)
	}

	// Every press and the switch itself are in the audit log.
	entries := auditEntries(t, c, "")
	started := find(t, entries, "settings:write create", "logs")
	if !strings.Contains(started.Summary, "Started moving the Log Store from engine duckdb to engine "+added.ID) {
		t.Errorf("start: %+v", started)
	}
	find(t, entries, "settings:write pause", "logs")
	find(t, entries, "settings:write resume", "logs")
	deleted := find(t, entries, "settings:write delete old-copy", "logs")
	if !strings.Contains(deleted.Summary, "Deleted the old copy of the Log Store on engine duckdb (2 days)") {
		t.Errorf("delete: %+v", deleted)
	}
}

// A move to a server that stops answering can be cancelled, and its connection removed;
// the store goes on as before.
func TestCancelAMoveToAnUnreachableServer(t *testing.T) {
	dir := t.TempDir()
	fs, err := storetest.Open(context.Background(), filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	conns, _ := storeengine.NewConnections(storeengine.NewRegistry(clickhouse.Engine()), fs, box, func(string) (string, bool) { return "", false })
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first := &memSide{days: map[time.Time]int64{day: 3}}
	subj := &memSubject{active: first, sides: map[string]*memSide{"duckdb": first}, hold: make(chan struct{})}
	newMover := func() *storemove.Mover {
		return storemove.New("logs", storemove.Options{Subject: subj, Ledger: fs, Label: "Log Store", Retry: 10 * time.Millisecond, CloseDelay: time.Millisecond})
	}
	mover := newMover()
	conns.Guard(func(id string) bool { return mover.Uses(id) })
	s := newUsersServer(t, func(o *Options) { o.Storage = conns; o.Moves = []*storemove.Mover{mover} })
	c := s.admin
	if w := c.do("POST", "/api/auth/login", `{"username":"admin","password":"`+goodPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	w := c.do("POST", "/api/storage/connections", `{"name":"Main","engine":"clickhouse","values":{"host":"192.0.2.30"}}`)
	var added struct{ ID string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &added) != nil {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs/cancel", ``); w.Code != http.StatusBadRequest {
		t.Errorf("cancelling with no move: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs", `{"target":"`+added.ID+`"}`); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs/pause", ``); w.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
	// Flowmon restarts while the server is down: the move waits for it.
	mover.Close()
	subj.down.Store(true)
	mover = newMover()
	if err := mover.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mover.Close()
	s.opts.Moves[0] = mover
	if w = c.do("DELETE", "/api/storage/connections/"+added.ID, ``); w.Code != http.StatusBadRequest {
		t.Fatalf("removing the connection of a move: %d %s", w.Code, w.Body)
	}
	if w = c.do("POST", "/api/storage/moves/logs/cancel", ``); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"phase":"idle"`) {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if w = c.do("DELETE", "/api/storage/connections/"+added.ID, ``); w.Code != http.StatusNoContent {
		t.Fatalf("removing the connection after the cancel: %d %s", w.Code, w.Body)
	}
	if st := mover.Status(); st.Phase != storemove.Idle || st.Active != "duckdb" || st.Target != "" {
		t.Errorf("%+v", st)
	}
	find(t, auditEntries(t, c, ""), "settings:write cancel", "logs")
}
