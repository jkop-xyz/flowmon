package storeengine_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
)

type memStore struct{ rows []storeengine.Row }

func (m *memStore) StorageConnections(context.Context) ([]storeengine.Row, error) { return m.rows, nil }
func (m *memStore) PutStorageConnection(_ context.Context, r storeengine.Row) error {
	m.rows = append(m.rows, r)
	return nil
}
func (m *memStore) DeleteStorageConnection(_ context.Context, id string) error {
	for i, r := range m.rows {
		if r.ID == id {
			m.rows = append(m.rows[:i], m.rows[i+1:]...)
		}
	}
	return nil
}

// pinged records every Values a fake engine's Ping got, to see where a password went.
var pinged []storeengine.Values

// fake is an engine whose Ping echoes the settings it got.
func fake() storeengine.Engine {
	return storeengine.Engine{Name: "fakedb", Label: "FakeDB", Fields: []storeengine.Field{
		{Key: "host", Label: "Host", Type: storeengine.Text, Required: true, Endpoint: true},
		{Key: "port", Label: "Port", Type: storeengine.Number, Default: "1234", Endpoint: true},
		{Key: "password", Label: "Password", Type: storeengine.Text, Secret: true},
		{Key: "tls", Label: "TLS", Type: storeengine.Bool, Default: "true", Endpoint: true},
	}, Ping: func(_ context.Context, v storeengine.Values) storeengine.Result {
		pinged = append(pinged, v)
		return storeengine.Result{Outcome: storeengine.OK, Message: v["host"] + ":" + v["port"] + " pw=" + v["password"]}
	}}
}

func newConns(t *testing.T, env map[string]string) (*storeengine.Connections, *memStore) {
	t.Helper()
	box, err := secret.LoadOrCreate(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st := &memStore{}
	c, err := storeengine.NewConnections(storeengine.NewRegistry(fake()), st, box, func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	return c, st
}

func TestSavedConnectionSealsItsSecret(t *testing.T) {
	ctx := context.Background()
	c, st := newConns(t, nil)
	added, err := c.Add(ctx, " Main ", "fakedb", storeengine.Values{"host": "192.0.2.10", "password": "hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(st.rows[0].Settings, "hunter2") {
		t.Fatalf("the stored settings hold the password: %s", st.rows[0].Settings)
	}
	list, _ := c.List(ctx)
	if len(list) != 1 || list[0].Name != "Main" || list[0].Values["port"] != "1234" || list[0].Values["password"] != "" ||
		len(list[0].SecretsSet) != 1 || list[0].SecretsSet[0] != "password" || list[0].FromEnv {
		t.Fatalf("%+v", list)
	}
	// Test with the password left blank uses the stored one; a typed one wins.
	r, _ := c.Test(ctx, added.ID, "", storeengine.Values{"host": "192.0.2.10"})
	if r.Message != "192.0.2.10:1234 pw=hunter2" {
		t.Fatalf("%+v", r)
	}
	r, _ = c.Test(ctx, added.ID, "", storeengine.Values{"host": "192.0.2.11", "password": "new"})
	if !strings.HasSuffix(r.Message, "pw=new") {
		t.Fatalf("%+v", r)
	}
	if err := c.Delete(ctx, added.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, added.ID); !errors.Is(err, storeengine.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestAddRejectsBadSettings(t *testing.T) {
	ctx := context.Background()
	c, _ := newConns(t, nil)
	if _, err := c.Add(ctx, "a", "fakedb", storeengine.Values{"host": "h"}); err != nil {
		t.Fatal(err)
	}
	for field, add := range map[string]func() error{
		"host": func() error { _, err := c.Add(ctx, "b", "fakedb", nil); return err },
		"port": func() error {
			_, err := c.Add(ctx, "c", "fakedb", storeengine.Values{"host": "h", "port": "x"})
			return err
		},
		"tls": func() error {
			_, err := c.Add(ctx, "d", "fakedb", storeengine.Values{"host": "h", "tls": "maybe"})
			return err
		},
		"name":   func() error { _, err := c.Add(ctx, "A", "fakedb", storeengine.Values{"host": "h"}); return err },
		"engine": func() error { _, err := c.Add(ctx, "e", "nope", storeengine.Values{"host": "h"}); return err },
	} {
		var inv *storeengine.InvalidError
		if err := add(); !errors.As(err, &inv) || inv.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestEnvironmentWinsAndIsReadOnly(t *testing.T) {
	ctx := context.Background()
	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, st := newConns(t, map[string]string{"FLOWMON_FAKEDB_HOST": "192.0.2.20", "FLOWMON_FAKEDB_PASSWORD_FILE": pwFile})
	st.rows = []storeengine.Row{{ID: "old", Name: "saved", Engine: "fakedb", Settings: `{"host":"198.51.100.1"}`}}
	list, _ := c.List(ctx)
	if len(list) != 1 || !list[0].FromEnv || list[0].ID != "fakedb" || list[0].Values["host"] != "192.0.2.20" || list[0].SecretsSet[0] != "password" {
		t.Fatalf("%+v", list)
	}
	if _, err := c.Add(ctx, "x", "fakedb", storeengine.Values{"host": "h"}); !errors.Is(err, storeengine.ErrLocked) {
		t.Fatalf("add: %v", err)
	}
	if err := c.Delete(ctx, "fakedb"); !errors.Is(err, storeengine.ErrLocked) {
		t.Fatalf("delete: %v", err)
	}
	if _, v, err := c.Values(ctx, "fakedb"); err != nil || v["password"] != "from-file" {
		t.Fatalf("%v %v", v, err)
	}
	r, _ := c.Test(ctx, "fakedb", "", nil)
	if r.Message != "192.0.2.20:1234 pw=from-file" {
		t.Fatalf("%+v", r)
	}
}

func TestBadEnvironmentStopsTheStart(t *testing.T) {
	box, _ := secret.LoadOrCreate(filepath.Join(t.TempDir(), "secret.key"))
	_, err := storeengine.NewConnections(storeengine.NewRegistry(fake()), &memStore{}, box,
		func(k string) (string, bool) {
			v, ok := map[string]string{"FLOWMON_FAKEDB_HOST": "h", "FLOWMON_FAKEDB_PORT": "abc"}[k]
			return v, ok
		})
	if err == nil || !strings.Contains(err.Error(), "FLOWMON_FAKEDB_PORT") {
		t.Fatalf("%v", err)
	}
}

func TestUndecryptableSecretIsReported(t *testing.T) {
	ctx := context.Background()
	c, st := newConns(t, nil)
	if _, err := c.Add(ctx, "m", "fakedb", storeengine.Values{"host": "h", "password": "pw"}); err != nil {
		t.Fatal(err)
	}
	other, _ := secret.LoadOrCreate(filepath.Join(t.TempDir(), "other.key"))
	c2, _ := storeengine.NewConnections(storeengine.NewRegistry(fake()), st, other, func(string) (string, bool) { return "", false })
	list, _ := c2.List(ctx)
	if len(list) != 1 || list[0].Problem == "" {
		t.Fatalf("%+v", list)
	}
	if r, err := c2.Test(ctx, list[0].ID, "", nil); err != nil || r.Outcome != storeengine.Failed {
		t.Fatalf("%+v %v", r, err)
	}
}

// A stored secret, and one from the environment, only goes to the endpoint it was
// entered for. A request that moves the connection has to type the secret again.
func TestStoredSecretsStayWithTheirEndpoint(t *testing.T) {
	ctx := context.Background()
	for name, setup := range map[string]func(t *testing.T) (*storeengine.Connections, string){
		"saved": func(t *testing.T) (*storeengine.Connections, string) {
			c, _ := newConns(t, nil)
			added, err := c.Add(ctx, "m", "fakedb", storeengine.Values{"host": "192.0.2.10", "password": "hunter2"})
			if err != nil {
				t.Fatal(err)
			}
			return c, added.ID
		},
		"environment": func(t *testing.T) (*storeengine.Connections, string) {
			c, _ := newConns(t, map[string]string{"FLOWMON_FAKEDB_HOST": "192.0.2.10", "FLOWMON_FAKEDB_PASSWORD": "hunter2"})
			return c, "fakedb"
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, id := setup(t)
			pinged = nil
			for field, moved := range map[string]storeengine.Values{
				"host": {"host": "198.51.100.7"},
				"port": {"port": "4321"},
				"tls":  {"tls": "false"},
			} {
				var inv *storeengine.InvalidError
				if _, err := c.Test(ctx, id, "", moved); !errors.As(err, &inv) || inv.Field != "password" {
					t.Errorf("moving %s: %v; want the password asked for again", field, err)
				}
			}
			if len(pinged) != 0 {
				t.Fatalf("a stored password was sent to %v", pinged)
			}
			// Unchanged settings, and the defaults spelled out, keep the stored password.
			if r, err := c.Test(ctx, id, "", storeengine.Values{"host": "192.0.2.10", "port": "1234", "tls": "true"}); err != nil || !strings.HasSuffix(r.Message, "pw=hunter2") {
				t.Errorf("same endpoint: %+v %v", r, err)
			}
			// Typing the password again allows the move.
			if r, err := c.Test(ctx, id, "", storeengine.Values{"host": "198.51.100.7", "password": "typed"}); err != nil || r.Message != "198.51.100.7:1234 pw=typed" {
				t.Errorf("moved with a typed password: %+v %v", r, err)
			}
			for _, p := range pinged {
				if p["host"] != "192.0.2.10" && p["password"] != "typed" {
					t.Errorf("the stored password reached %s", p["host"])
				}
			}
		})
	}
}

func TestResolveRejectsBadNumbers(t *testing.T) {
	e := storeengine.Engine{Fields: []storeengine.Field{{Key: "n", Label: "N", Type: storeengine.Number, Min: 1, Max: 10}}}
	for _, bad := range []string{"0", "11", "+5", "-1", "1.5", "x"} {
		if _, err := e.Resolve(storeengine.Values{"n": bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := e.Resolve(storeengine.Values{"n": "10"}); err != nil {
		t.Error(err)
	}
}

// A connection a store uses, moves to or keeps its old copy on can't be removed: the data
// on it would be left with no way to reach it.
func TestDeleteRefusesAConnectionInUse(t *testing.T) {
	ctx := context.Background()
	c, _ := newConns(t, nil)
	added, err := c.Add(ctx, "Main", "fakedb", storeengine.Values{"host": "192.0.2.9"})
	if err != nil {
		t.Fatal(err)
	}
	inUse := true
	c.Guard(func(id string) bool { return inUse && id == added.ID })
	if err := c.Delete(ctx, added.ID); !errors.Is(err, storeengine.ErrInUse) {
		t.Fatalf("deleted a connection in use: %v", err)
	}
	inUse = false
	if err := c.Delete(ctx, added.ID); err != nil {
		t.Fatal(err)
	}
}

// A store moved to a saved connection must find it again after the environment starts to
// set that engine: Values still opens it, and the page lists it while a store uses it.
func TestSavedConnectionOutlivesTheEnvironmentSettingTheEngine(t *testing.T) {
	ctx := context.Background()
	box, err := secret.LoadOrCreate(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st := &memStore{}
	open := func(env map[string]string) *storeengine.Connections {
		c, err := storeengine.NewConnections(storeengine.NewRegistry(fake()), st, box, func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	added, err := open(nil).Add(ctx, "Saved", "fakedb", storeengine.Values{"host": "192.0.2.9", "password": "pw"})
	if err != nil {
		t.Fatal(err)
	}
	c := open(map[string]string{"FLOWMON_FAKEDB_HOST": "192.0.2.77"})
	engine, v, err := c.Values(ctx, added.ID)
	if err != nil || engine != "fakedb" || v["host"] != "192.0.2.9" || v["password"] != "pw" {
		t.Fatalf("the saved connection under the environment: %q %v %v", engine, v, err)
	}
	if list, _ := c.List(ctx); len(list) != 1 || !list[0].FromEnv {
		t.Fatalf("the list shows a saved connection nothing uses: %+v", list)
	}
	c.Guard(func(id string) bool { return id == added.ID })
	if list, _ := c.List(ctx); len(list) != 2 || list[1].ID != added.ID {
		t.Fatalf("the list hides the connection a store uses: %+v", list)
	}
}

// A move may start using a connection between the check and the delete: Delete asks again
// afterwards and puts the connection back.
func TestDeleteRestoresAConnectionAMoveStartedUsing(t *testing.T) {
	ctx := context.Background()
	c, st := newConns(t, nil)
	added, err := c.Add(ctx, "Main", "fakedb", storeengine.Values{"host": "192.0.2.9"})
	if err != nil {
		t.Fatal(err)
	}
	asks := 0
	c.Guard(func(string) bool { asks++; return asks > 1 })
	if err := c.Delete(ctx, added.ID); !errors.Is(err, storeengine.ErrInUse) {
		t.Fatalf("%v", err)
	}
	if len(st.rows) != 1 || st.rows[0].ID != added.ID || !c.Exists(ctx, added.ID) {
		t.Fatalf("the connection wasn't put back: %+v", st.rows)
	}
}
