package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

func TestStorageEndpoints(t *testing.T) {
	dir := t.TempDir()
	fs, err := storetest.Open(context.Background(), filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	conns, err := storeengine.NewConnections(storeengine.NewRegistry(clickhouse.Engine()), fs, box, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, h: New(Options{UI: builtUI, Storage: conns})}

	rec := c.do("GET", "/api/storage", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"clickhouse"`) || !strings.Contains(rec.Body.String(), `"secret":true`) || !strings.Contains(rec.Body.String(), `"connections":[]`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/storage/connections", `{"name":"Main","engine":"clickhouse","values":{"host":"192.0.2.30","password":"hunter2"}}`)
	var added struct{ ID string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &added) != nil || added.ID == "" || strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("GET", "/api/storage", ""); strings.Contains(rec.Body.String(), "hunter2") || !strings.Contains(rec.Body.String(), `"secretsSet":["password"]`) {
		t.Fatalf("the list shows the password or hides that one is set: %s", rec.Body)
	}
	rec = c.do("POST", "/api/storage/connections", `{"name":"Main","engine":"clickhouse","values":{"host":"h"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"name"`) {
		t.Errorf("duplicate name: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/storage/test", `{"engine":"clickhouse","values":{"host":"127.0.0.1","port":"1"}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"outcome":"unreachable"`) {
		t.Errorf("test: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/storage/test", `{"engine":"clickhouse","values":{}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"host"`) {
		t.Errorf("test without host: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("DELETE", "/api/storage/connections/"+added.ID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("DELETE", "/api/storage/connections/"+added.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete again: %d %s", rec.Code, rec.Body)
	}
}

// A saved connection is tested with its stored password, against a real server.
func TestStorageTestSavedConnection(t *testing.T) {
	v := clickhousetest.NewDatabase(t)
	dir := t.TempDir()
	fs, err := storetest.Open(context.Background(), filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	conns, _ := storeengine.NewConnections(storeengine.NewRegistry(clickhouse.Engine()), fs, box, func(string) (string, bool) { return "", false })
	c := &client{t: t, h: New(Options{UI: builtUI, Storage: conns})}
	body, _ := json.Marshal(map[string]any{"name": "Test", "engine": "clickhouse", "values": v})
	rec := c.do("POST", "/api/storage/connections", string(body))
	var added struct{ ID string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &added) != nil {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/storage/test", `{"id":"`+added.ID+`","values":{"host":"`+v[clickhouse.Host]+`"}}`)
	if !strings.Contains(rec.Body.String(), `"outcome":"ok"`) {
		t.Fatalf("saved connection: %d %s", rec.Code, rec.Body)
	}
	// Pointing a saved connection at another host doesn't send its password along.
	rec = c.do("POST", "/api/storage/test", `{"id":"`+added.ID+`","values":{"host":"198.51.100.7"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"password"`) {
		t.Fatalf("moved host: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/storage/test", `{"id":"`+added.ID+`","values":{"password":"wrong"}}`)
	if !strings.Contains(rec.Body.String(), `"outcome":"wrong-login"`) {
		t.Fatalf("typed password wins: %d %s", rec.Code, rec.Body)
	}
}
