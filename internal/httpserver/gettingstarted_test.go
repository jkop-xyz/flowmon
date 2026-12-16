package httpserver

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/setup"
)

func TestGettingStartedDismissalIsPerUser(t *testing.T) {
	dir := t.TempDir()
	holder := &appstore.Holder{}
	t.Cleanup(func() {
		if s := holder.Get(); s != nil {
			s.Close()
		}
	})
	m := auth.NewManager(holder.Get, auth.Options{})
	ctrl := setup.New(setup.Options{Holder: holder, Auth: m, BootstrapPath: filepath.Join(dir, "bootstrap.json"), DefaultSQLitePath: filepath.Join(dir, "flowmon.db")})
	h := New(Options{UI: builtUI, Auth: m, Setup: ctrl, AppStore: holder})
	alice := &client{t: t, h: h}
	anon := &client{t: t, h: h}

	const path = "/api/me/getting-started"
	if w := anon.do("GET", path, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("without a session: %d", w.Code)
	}
	if w := alice.do("POST", "/api/setup/database", `{"token":"`+ctrl.Token()+`","database":{"driver":"sqlite"}}`); w.Code != http.StatusOK {
		t.Fatalf("database step: %d %s", w.Code, w.Body)
	}
	if w := alice.do("POST", "/api/setup/admin", `{"token":"`+ctrl.Token()+`","username":"alice","password":"long enough password"}`); w.Code != http.StatusOK {
		t.Fatalf("admin step: %d %s", w.Code, w.Body)
	}
	hash, err := auth.HashPassword("another long password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Get().CreateUser(context.Background(), "bob", hash, "viewer", time.Now()); err != nil {
		t.Fatal(err)
	}
	bob := &client{t: t, h: h}
	if w := bob.do("POST", "/api/auth/login", `{"username":"bob","password":"another long password"}`); w.Code != http.StatusOK {
		t.Fatalf("bob login: %d %s", w.Code, w.Body)
	}

	body := func(w interface{ String() string }) string { return strings.TrimSpace(w.String()) }
	if w := alice.do("GET", path, ""); w.Code != http.StatusOK || body(w.Body) != `{"dismissed":false}` {
		t.Errorf("never dismissed: %d %s", w.Code, w.Body)
	}
	if w := alice.do("PUT", path, `{"dismissed":true}`); w.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body)
	}
	if w := alice.do("GET", path, ""); body(w.Body) != `{"dismissed":true}` {
		t.Errorf("read back: %s", w.Body)
	}
	if w := bob.do("GET", path, ""); body(w.Body) != `{"dismissed":false}` {
		t.Errorf("bob sees alice's dismissal: %s", w.Body)
	}
	if w := alice.do("PUT", path, `{"dismissed":"yes"}`); w.Code != http.StatusBadRequest {
		t.Errorf("a non-boolean: %d", w.Code)
	}
}
