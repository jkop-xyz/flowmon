package httpserver

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/notify"
	"github.com/jkop-xyz/flowmon/internal/secret"
)

// Log Rules, their templates and the Events with log lines are for users who may read logs.
func TestLogRulesAreHiddenFromThoseWhoCannotReadLogs(t *testing.T) {
	ctx := context.Background()
	var eng *notify.Engine
	s := newUsersServer(t, func(o *Options) {
		dir := t.TempDir()
		store, err := flowstore.Open(ctx, filepath.Join(dir, "f.duckdb"), flowstore.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
		m := notify.New(notify.Options{Store: store, Box: box, Version: "test"})
		eng = notify.NewEngine(notify.EngineOptions{Store: store, Channels: m})
		if err := eng.Seed(ctx); err != nil {
			t.Fatal(err)
		}
		o.Notifications, o.NotificationLog = m, eng
	})
	operator, _ := s.signedIn("op", "operator")
	viewer, _ := s.signedIn("vw", "viewer")
	on := true
	if _, err := eng.UpdateRule(ctx, "auth_failed", notify.RuleUpdate{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if err := eng.Emit(ctx, notify.Event{Rule: "auth_failed", Kind: notify.KindLogMatch, Subject: "198.51.100.7", Data: notify.LogMatchData{First: "secret line"}}); err != nil {
		t.Fatal(err)
	}
	if err := eng.Emit(ctx, notify.Event{Rule: "new_device", Kind: notify.KindNewDevice, Subject: "aa:bb:cc:00:00:01", Data: notify.NewDeviceData{Seen: "now"}}); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]*client{"admin": s.admin, "operator": operator} {
		for path, want := range map[string]string{"/api/notifications/templates": `"id":"log_match"`, "/api/notifications/rules": `"id":"auth_failed"`, "/api/notifications/events": "secret line"} {
			if w := c.do("GET", path, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
				t.Errorf("%s %s: %d, missing %s", name, path, w.Code, want)
			}
		}
	}
	for path, hidden := range map[string]string{"/api/notifications/templates": "log_match", "/api/notifications/rules": "auth_failed", "/api/notifications/events": "secret line"} {
		w := viewer.do("GET", path, "")
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), hidden) || strings.Contains(w.Body.String(), "log_") {
			t.Errorf("viewer %s: %d shows %s: %s", path, w.Code, hidden, w.Body)
		}
	}
	if w := viewer.do("GET", "/api/notifications/events", ""); !strings.Contains(w.Body.String(), "New Device") {
		t.Errorf("viewer lost the other Events: %s", w.Body)
	}

	// Mutes of log Events are hidden too, and a token that can't read logs can't make or lift one.
	if w := s.admin.do("POST", "/api/notifications/mutes", `{"subject":"logs:198.51.100.7","duration":"1d"}`); w.Code != http.StatusOK {
		t.Fatalf("mute: %d %s", w.Code, w.Body)
	}
	if w := s.admin.do("POST", "/api/notifications/mutes", `{"subject":"aa:bb:cc:00:00:01","duration":"1d"}`); w.Code != http.StatusOK {
		t.Fatalf("mute: %d %s", w.Code, w.Body)
	}
	if w := operator.do("GET", "/api/notifications/mutes", ""); !strings.Contains(w.Body.String(), "logs:198.51.100.7") {
		t.Errorf("operator mutes: %s", w.Body)
	}
	if w := viewer.do("GET", "/api/notifications/mutes", ""); strings.Contains(w.Body.String(), "logs:") || !strings.Contains(w.Body.String(), "aa:bb:cc:00:00:01") {
		t.Errorf("viewer mutes: %s", w.Body)
	}
	muteTok, _ := issue(t, s.admin, "mute-only", "30d", "read", "notifications:mute")
	if code := s.withToken(muteTok, "POST", "/api/notifications/mutes", `{"subject":"logs:x","duration":"1d"}`); code != http.StatusForbidden {
		t.Errorf("mute a log subject without logs:read: %d", code)
	}
	if code := s.withToken(muteTok, "DELETE", "/api/notifications/mutes/logs:198.51.100.7", ``); code != http.StatusForbidden {
		t.Errorf("unmute a log subject without logs:read: %d", code)
	}

	// A token that may write Rules but not read logs can't make, preview, change or delete one.
	secretTok, _ := issue(t, s.admin, "rules-only", "30d", "read", "rules:write")
	for _, call := range [][3]string{
		{"POST", "/api/notifications/rules", `{"template":"log_match","params":{}}`},
		{"POST", "/api/notifications/rules/preview", `{"template":"log_match","params":{}}`},
		{"PUT", "/api/notifications/rules/auth_failed", `{"enabled":false}`},
		{"DELETE", "/api/notifications/rules/auth_failed", ``},
		{"POST", "/api/notifications/rules/auth_failed/message/preview", `{"kind":"log_match"}`},
	} {
		if code := s.withToken(secretTok, call[0], call[1], call[2]); code != http.StatusForbidden {
			t.Errorf("%s %s with a token that can't read logs: %d", call[0], call[1], code)
		}
	}
}
