package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/notify"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

func TestNotificationActivityRulesAndMutes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storetest.Open(ctx, filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer far.Close()
	m := notify.New(notify.Options{Store: store, Box: box, Version: "test"})
	ch, err := m.Create(ctx, notify.Input{Kind: "webhook", Name: "Hook", Enabled: true, Settings: map[string]string{"url": far.URL}})
	if err != nil {
		t.Fatal(err)
	}
	eng := notify.NewEngine(notify.EngineOptions{Store: store, Channels: m})
	if err := eng.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, h: New(Options{UI: builtUI, Notifications: m, NotificationLog: eng})}

	for _, mac := range []string{"aa:bb:cc:00:00:01", "aa:bb:cc:00:00:02"} {
		err := eng.Emit(ctx, notify.Event{Rule: "new_device", Kind: notify.KindNewDevice, Subject: mac,
			Data: notify.NewDeviceData{Device: notify.DeviceRef{MAC: mac, Name: "Dev " + mac[len(mac)-1:]}, Seen: "now"}})
		if err != nil {
			t.Fatal(err)
		}
	}

	rec := c.do("GET", "/api/notifications/events?subject=aa:bb:cc:00:00:02", "")
	var page notify.EventPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK || page.Total != 1 || page.Events[0].Title != "New Device: Dev 2" ||
		len(page.Events[0].Deliveries) != 1 || page.Events[0].Deliveries[0].ChannelName != "Hook" || page.Events[0].Deliveries[0].State != "pending" {
		t.Fatalf("events: %d %s", rec.Code, rec.Body)
	}
	dev2 := page.Events[0]
	// A page past the first, and the problems filter (these notices are not problems).
	rec = c.do("GET", "/api/notifications/events?limit=1&offset=1", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK || page.Total != 2 || len(page.Events) != 1 {
		t.Fatalf("second page: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("GET", "/api/notifications/events?problems=1", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK || page.Total != 0 || len(page.Events) != 0 {
		t.Fatalf("problems: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("GET", "/api/notifications/events?kind=nothing", ""); !strings.Contains(rec.Body.String(), `"events":[]`) {
		t.Errorf("no match: %s", rec.Body)
	}
	if rec = c.do("GET", "/api/notifications/events?from=yesterday", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad from: %d", rec.Code)
	}
	// Needs attention's digest of the day: a run per Device, named as Activity names it.
	rec = c.do("GET", "/api/notifications/attention", "")
	var digest notify.EventDigest
	if err := json.Unmarshal(rec.Body.Bytes(), &digest); err != nil || rec.Code != http.StatusOK || digest.Events != 2 || len(digest.Runs) != 2 ||
		digest.Runs[0].Subject != "aa:bb:cc:00:00:02" || digest.Runs[0].Count != 1 || digest.Runs[0].Title != "New Device: Dev 2" ||
		digest.Runs[0].RuleName != dev2.RuleName || digest.Runs[0].KindLabel != dev2.KindLabel || digest.Runs[0].Problem {
		t.Fatalf("attention: %d %s", rec.Code, rec.Body)
	}

	rec = c.do("GET", "/api/notifications/rules", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"flows_stopped"`) || !strings.Contains(rec.Body.String(), `"recipients":["`+ch.ID+`"]`) {
		t.Fatalf("rules: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("PUT", "/api/notifications/rules/new_device", `{"enabled":false,"recipients":[],"cooldownSeconds":600}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) || !strings.Contains(rec.Body.String(), `"cooldownSeconds":600`) {
		t.Errorf("update: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("PUT", "/api/notifications/rules/new_device", `{"recipients":["gone"]}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"recipients"`) {
		t.Errorf("bad recipient: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("PUT", "/api/notifications/rules/nope", `{}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown rule: %d", rec.Code)
	}

	if rec = c.do("POST", "/api/notifications/mutes", `{"subject":"aa:bb:cc:00:00:01","duration":"1d"}`); rec.Code != http.StatusOK {
		t.Fatalf("mute: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("POST", "/api/notifications/mutes", `{"subject":"x","duration":"2y"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad duration: %d", rec.Code)
	}
	if rec = c.do("GET", "/api/notifications/mutes", ""); !strings.Contains(rec.Body.String(), "aa:bb:cc:00:00:01") {
		t.Errorf("mutes: %s", rec.Body)
	}
	if rec = c.do("DELETE", "/api/notifications/mutes/aa:bb:cc:00:00:01", ""); rec.Code != http.StatusNoContent {
		t.Errorf("unmute: %d", rec.Code)
	}
	if rec = c.do("GET", "/api/notifications/mutes", ""); rec.Body.String() != "[]\n" {
		t.Errorf("mutes after: %q", rec.Body)
	}
	// A Local Host without a known MAC is muted by its address.
	for _, addr := range []string{"192.0.2.44", "2001:db8::44"} {
		if rec = c.do("POST", "/api/notifications/mutes", `{"subject":"`+addr+`","duration":"forever"}`); rec.Code != http.StatusOK {
			t.Fatalf("mute %s: %d %s", addr, rec.Code, rec.Body)
		}
		if rec = c.do("GET", "/api/notifications/mutes", ""); !strings.Contains(rec.Body.String(), `"subject":"`+addr+`"`) {
			t.Errorf("mutes lack %s: %s", addr, rec.Body)
		}
		if rec = c.do("DELETE", "/api/notifications/mutes/"+strings.ReplaceAll(addr, ":", "%3A"), ""); rec.Code != http.StatusNoContent {
			t.Fatalf("unmute %s: %d %s", addr, rec.Code, rec.Body)
		}
		if rec = c.do("GET", "/api/notifications/mutes", ""); rec.Body.String() != "[]\n" {
			t.Errorf("mutes after unmuting %s: %q", addr, rec.Body)
		}
	}
}
