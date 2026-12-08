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

// fake is an engine whose Ping echoes the settings it got.
func fake() storeengine.Engine {
	return storeengine.Engine{Name: "fakedb", Label: "FakeDB", Fields: []storeengine.Field{
		{Key: "host", Label: "Host", Type: storeengine.Text, Required: true},
		{Key: "port", Label: "Port", Type: storeengine.Number, Default: "1234"},
		{Key: "password", Label: "Password", Type: storeengine.Text, Secret: true},
		{Key: "tls", Label: "TLS", Type: storeengine.Bool},
	}, Ping: func(_ context.Context, v storeengine.Values) storeengine.Result {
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
	r, _ := c.Test(ctx, added.ID, "", storeengine.Values{"host": "192.0.2.11"})
	if r.Message != "192.0.2.11:1234 pw=hunter2" {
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
