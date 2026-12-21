package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/notify"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

func TestNotificationChannelEndpoints(t *testing.T) {
	dir := t.TempDir()
	store, err := storetest.Open(context.Background(), filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	m := notify.New(notify.Options{Store: store, Box: box, Version: "test"})
	c := &client{t: t, h: New(Options{UI: builtUI, Notifications: m})}

	// Far end: accepts the right token and answers ntfy's 401 otherwise.
	var lastAuth string
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		lastAuth = r.Header.Get("Authorization")
		if lastAuth != "Bearer right" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":40101,"http":401,"error":"unauthorized"}`))
		}
	}))
	defer far.Close()

	rec := c.do("GET", "/api/notifications/kinds", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"kind":"ntfy"`) || !strings.Contains(rec.Body.String(), `"kind":"webhook"`) ||
		!strings.Contains(rec.Body.String(), `"type":"secret"`) {
		t.Fatalf("kinds: %d %s", rec.Code, rec.Body)
	}

	rec = c.do("POST", "/api/notifications/channels", `{"kind":"ntfy","name":"","enabled":true,"settings":{},"secrets":{"topic":"t"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"name"`) {
		t.Errorf("no name: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/notifications/channels", `{"kind":"ntfy","name":"Phone","enabled":true,"settings":{"server":"`+far.URL+`"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"topic"`) {
		t.Errorf("no topic: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/notifications/channels", `{"kind":"ntfy","name":"Phone","enabled":true,"settings":{"server":"`+far.URL+`"},"secrets":{"topic":"t","token":"wrong"}}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "wrong") || !strings.Contains(rec.Body.String(), `"secretsSet":["token","topic"]`) {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	var st notify.Status
	_ = json.Unmarshal(rec.Body.Bytes(), &st)

	// The list never carries a secret.
	rec = c.do("GET", "/api/notifications/channels", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "wrong") || !strings.Contains(rec.Body.String(), `"name":"Phone"`) {
		t.Errorf("list: %d %s", rec.Code, rec.Body)
	}

	// A wrong token shows the far end's error, with a 200: the test ran.
	rec = c.do("POST", "/api/notifications/channels/"+st.ID+"/test", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), `ntfy: 401 Unauthorized: {\"code\":40101`) {
		t.Errorf("failing test: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("GET", "/api/notifications/channels", "")
	if !strings.Contains(rec.Body.String(), `"lastTest":{`) || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Errorf("the list lacks the last test: %s", rec.Body)
	}

	// Editing without a secret keeps the stored one; typing one replaces it.
	rec = c.do("PUT", "/api/notifications/channels/"+st.ID, `{"name":"Phone 2","enabled":true,"settings":{"server":"`+far.URL+`"},"secrets":{"topic":"t","token":"right"}}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "right") {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/notifications/channels/"+st.ID+"/test", "")
	if !strings.Contains(rec.Body.String(), `"ok":true`) || lastAuth != "Bearer right" {
		t.Errorf("test after replacing the token: %s (auth %q)", rec.Body, lastAuth)
	}
	rec = c.do("PUT", "/api/notifications/channels/"+st.ID, `{"name":"Phone 3","enabled":false,"settings":{"server":"`+far.URL+`"},"secrets":{"topic":"t2"}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"secretsSet":["token","topic"]`) || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("edit without a secret: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/notifications/channels/"+st.ID+"/test", "")
	if !strings.Contains(rec.Body.String(), `"ok":true`) || lastAuth != "Bearer right" {
		t.Errorf("the omitted token was not kept: %s (auth %q)", rec.Body, lastAuth)
	}
	rec = c.do("PUT", "/api/notifications/channels/"+st.ID, `{"name":"Phone 3","enabled":true,"settings":{"server":"`+far.URL+`"},"secrets":{"topic":"t2","token":""}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"secretsSet":["topic"]`) {
		t.Fatalf("clearing the token: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/notifications/channels/"+st.ID+"/test", "")
	if !strings.Contains(rec.Body.String(), `"ok":false`) || lastAuth != "" {
		t.Errorf("the cleared token was still sent: %s (auth %q)", rec.Body, lastAuth)
	}

	// Testing unsaved settings, with the stored secrets when an id is given.
	rec = c.do("PUT", "/api/notifications/channels/"+st.ID, `{"name":"Phone 3","enabled":true,"settings":{"server":"`+far.URL+`"},"secrets":{"topic":"t2","token":"right"}}`)
	rec = c.do("POST", "/api/notifications/channels/test", `{"id":"`+st.ID+`","kind":"ntfy","name":"x","settings":{"server":"`+far.URL+`"},"secrets":{"topic":"other"}}`)
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Errorf("unsaved test with the stored token: %s", rec.Body)
	}
	rec = c.do("POST", "/api/notifications/channels/test", `{"kind":"ntfy","name":"x","settings":{"server":"`+far.URL+`"},"secrets":{"topic":"other"}}`)
	if !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "401") || !strings.Contains(rec.Body.String(), `"diagnosis":{"code":"credentials_rejected"`) {
		t.Errorf("unsaved test without a token: %s", rec.Body)
	}
	rec = c.do("POST", "/api/notifications/channels/test", `{"kind":"ntfy","name":"x","settings":{"server":"`+far.URL+`"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"topic"`) {
		t.Errorf("unsaved test with a missing topic: %d %s", rec.Code, rec.Body)
	}
	if len(m.List()) != 1 {
		t.Errorf("testing unsaved settings saved a channel")
	}

	// Unknown channel, and delete.
	if rec = c.do("POST", "/api/notifications/channels/nope/test", ""); rec.Code != http.StatusNotFound {
		t.Errorf("test of an unknown id: %d", rec.Code)
	}
	if rec = c.do("DELETE", "/api/notifications/channels/"+st.ID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("DELETE", "/api/notifications/channels/"+st.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("second delete: %d", rec.Code)
	}
	rec = c.do("GET", "/api/notifications/channels", "")
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("list after delete: %s", rec.Body)
	}
}
