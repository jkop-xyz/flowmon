package notify

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

type env struct {
	dir   string
	store *storetest.Stores
	box   *secret.Box
	m     *Manager
	pub   string
}

func newEnv(t *testing.T, dir string) *env {
	t.Helper()
	ctx := context.Background()
	if dir == "" {
		dir = t.TempDir()
	}
	store, err := storetest.Open(ctx, filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{dir: dir, store: store, box: box}
	// Personal Channels here reach the tests' local receivers.
	e.m = New(Options{Store: store, Box: box, Version: "test", PublicURL: func() string { return e.pub }, PersonalClient: NewClient()})
	if err := e.m.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestSecretsAreSealedAndSurviveReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	srv, got := receiver(t, 200, "")
	store, err := storetest.Open(ctx, filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	m := New(Options{Store: store, Box: box, Version: "1.2.3"})
	st, err := m.Create(ctx, Input{Kind: "ntfy", Name: "Phone", Enabled: true,
		Settings: map[string]string{"server": srv.URL}, Secrets: map[string]string{"topic": "t", "token": "tk_very_secret"}})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), "tk_very_secret") || strings.Join(st.SecretsSet, ",") != "token,topic" {
		t.Errorf("status = %s", b)
	}

	// The stored row holds no plain secret.
	rows, err := store.NotificationChannels(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v, %v", rows, err)
	}
	if strings.Contains(rows[0].Secrets, "tk_very_secret") || strings.Contains(rows[0].Settings, "tk_very_secret") || !strings.Contains(rows[0].Secrets, "enc:v1:") {
		t.Errorf("stored secrets = %s", rows[0].Secrets)
	}
	store.Close()
	raw, _ := rawTable(t, filepath.Join(dir, "f.duckdb"))
	if strings.Contains(raw, "tk_very_secret") {
		t.Error("the secret is in the Flow Store file in plain text")
	}

	// After a restart the Channel is there and still sends with its secret.
	e := newEnv(t, dir)
	list := e.m.List()
	if len(list) != 1 || list[0].Name != "Phone" || !list[0].Enabled || list[0].Problem != "" {
		t.Fatalf("after reopen: %+v", list)
	}
	if err := e.m.Test(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("Authorization") != "Bearer tk_very_secret" || got.Header.Get("User-Agent") != "flowmon/test" {
		t.Errorf("headers = %v", got.Header)
	}
}

// rawTable reads the whole file as text, so a plain secret anywhere in it would show.
func rawTable(t *testing.T, path string) (string, error) {
	t.Helper()
	b, err := os.ReadFile(path)
	return string(b), err
}

func TestUndecryptableSecretsLoadDisabledWithAProblem(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "")
	st, err := e.m.Create(ctx, Input{Kind: "webhook", Name: "Hook", Enabled: true,
		Settings: map[string]string{"url": "http://hook.example"}, Secrets: map[string]string{"signingSecret": "abc"}})
	if err != nil {
		t.Fatal(err)
	}
	// A new key, as if secret.key were replaced.
	other, _ := secret.LoadOrCreate(filepath.Join(t.TempDir(), "other.key"))
	m := New(Options{Store: e.store, Box: other})
	if err := m.Load(ctx); err != nil {
		t.Fatal(err)
	}
	got := m.List()[0]
	if got.Enabled || got.Problem == "" || got.ID != st.ID || len(got.SecretsSet) != 0 {
		t.Errorf("channel = %+v", got)
	}
	if err := m.Test(ctx, st.ID); err == nil || !strings.Contains(err.Error(), "decrypted") {
		t.Errorf("test err = %v", err)
	}
	// Entering the secrets again repairs it.
	fixed, err := m.Update(ctx, st.ID, Input{Name: "Hook", Enabled: true,
		Settings: map[string]string{"url": "http://hook.example"}, Secrets: map[string]string{"signingSecret": "abc"}})
	if err != nil || fixed.Problem != "" || !fixed.Enabled {
		t.Errorf("fixed = %+v, %v", fixed, err)
	}
}

func TestUpdateKeepsOrClearsSecrets(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "")
	st, err := e.m.Create(ctx, Input{Kind: "webhook", Name: "Hook", Enabled: true,
		Settings: map[string]string{"url": "http://a.example"},
		Secrets:  map[string]string{"headers": "X-Key: 1", "signingSecret": "abc"}})
	if err != nil {
		t.Fatal(err)
	}
	// Omitted: kept. Empty: cleared.
	st, err = e.m.Update(ctx, st.ID, Input{Name: "Hook 2", Enabled: false,
		Settings: map[string]string{"url": "http://a.example/"}, Secrets: map[string]string{"headers": ""}})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.SecretsSet) != 1 || st.SecretsSet[0] != "signingSecret" || st.Name != "Hook 2" || st.Enabled || st.Settings["url"] != "http://a.example/" {
		t.Errorf("status = %+v", st)
	}
	if _, err := e.m.Update(ctx, st.ID, Input{Kind: "ntfy", Name: "x", Settings: map[string]string{"topic": "t"}}); err == nil {
		t.Error("the kind changed")
	}
	if _, err := e.m.Update(ctx, "nope", Input{Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestTestResultAndPublicLink(t *testing.T) {
	ctx := context.Background()
	srv, got := receiver(t, 200, "")
	e := newEnv(t, "")
	st, _ := e.m.Create(ctx, Input{Kind: "webhook", Name: "Hook", Settings: map[string]string{"url": srv.URL}})

	// Without a Public URL the test goes without a link.
	if err := e.m.Test(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(got.Body, &body)
	if body["title"] != "Test from Flowmon" || body["link"] != "" {
		t.Errorf("body = %s", got.Body)
	}
	e.pub = "https://flowmon.example.net"
	_ = e.m.Test(ctx, st.ID)
	_ = json.Unmarshal(got.Body, &body)
	if body["link"] != "https://flowmon.example.net/notifications/channels" {
		t.Errorf("link = %v", body["link"])
	}
	if l := e.m.List()[0].LastTest; l == nil || !l.OK {
		t.Errorf("last test = %+v", l)
	}

	// A failing far end is the error, and the last result says so.
	bad, _ := receiver(t, 403, "forbidden here")
	st2, _ := e.m.Create(ctx, Input{Kind: "webhook", Name: "Bad", Settings: map[string]string{"url": bad.URL}})
	if err := e.m.Test(ctx, st2.ID); err == nil || err.Error() != "webhook: 403 Forbidden: forbidden here" {
		t.Errorf("err = %v", err)
	}
	for _, s := range e.m.List() {
		if s.ID == st2.ID && (s.LastTest == nil || s.LastTest.OK || !strings.Contains(s.LastTest.Message, "403")) {
			t.Errorf("last test = %+v", s.LastTest)
		}
	}
}

func TestSavingTheSettingsJustTestedKeepsTheTest(t *testing.T) {
	ctx := context.Background()
	srv, _ := receiver(t, 200, "")
	other, _ := receiver(t, 200, "")
	e := newEnv(t, "")
	hook := Input{Kind: "webhook", Name: "Hook", Settings: map[string]string{"url": srv.URL}, Secrets: map[string]string{"signingSecret": "abc"}}
	lastTest := func(id string) *TestResult {
		for _, s := range e.m.List() {
			if s.ID == id {
				return s.LastTest
			}
		}
		return nil
	}

	// Tested in the Add dialog, then added: it was tested.
	if err := e.m.TestInput(ctx, "", hook); err != nil {
		t.Fatal(err)
	}
	st, err := e.m.Create(ctx, hook)
	if err != nil {
		t.Fatal(err)
	}
	if l := lastTest(st.ID); l == nil || !l.OK {
		t.Errorf("added after its test: last test = %+v", l)
	}

	// Changed after the test, or with another secret: that test wasn't of it.
	if err := e.m.TestInput(ctx, "", hook); err != nil {
		t.Fatal(err)
	}
	moved := hook
	moved.Settings = map[string]string{"url": other.URL}
	st2, _ := e.m.Create(ctx, moved)
	if l := lastTest(st2.ID); l != nil {
		t.Errorf("added with other settings: last test = %+v", l)
	}
	resigned := hook
	resigned.Secrets = map[string]string{"signingSecret": "xyz"}
	st3, _ := e.m.Create(ctx, resigned)
	if l := lastTest(st3.ID); l != nil {
		t.Errorf("added with another secret: last test = %+v", l)
	}

	// A test counts once, and only for its owner.
	if err := e.m.TestInputFor(ctx, "u1", "", moved); err != nil {
		t.Fatal(err)
	}
	st4, _ := e.m.Create(ctx, moved)
	if l := lastTest(st4.ID); l != nil {
		t.Errorf("another owner's test: last test = %+v", l)
	}

	// A failed test in the Edit dialog, then saved: the failure is its last test.
	bad, _ := receiver(t, 403, "forbidden here")
	failing := Input{Name: "Hook", Settings: map[string]string{"url": bad.URL}, Secrets: map[string]string{"signingSecret": "abc"}}
	_ = e.m.TestInput(ctx, st.ID, failing)
	if _, err := e.m.Update(ctx, st.ID, failing); err != nil {
		t.Fatal(err)
	}
	if l := lastTest(st.ID); l == nil || l.OK {
		t.Errorf("saved after a failed test: last test = %+v", l)
	}
	// Saved again untested, it keeps that result.
	if _, err := e.m.Update(ctx, st.ID, failing); err != nil {
		t.Fatal(err)
	}
	if l := lastTest(st.ID); l == nil || l.OK {
		t.Errorf("saved again: last test = %+v", l)
	}
}

func TestChangedSettingsDropTheLastTest(t *testing.T) {
	ctx := context.Background()
	srv, _ := receiver(t, 200, "")
	other, _ := receiver(t, 200, "")
	e := newEnv(t, "")
	hook := Input{Kind: "webhook", Name: "Hook", Settings: map[string]string{"url": srv.URL}, Secrets: map[string]string{"signingSecret": "abc"}}
	st, err := e.m.Create(ctx, hook)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.m.Test(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	// Renamed or switched off, it sends through the same settings: still tested.
	renamed := Input{Name: "Renamed", Settings: hook.Settings}
	if st, err = e.m.Update(ctx, st.ID, renamed); err != nil || st.LastTest == nil || !st.LastTest.OK {
		t.Fatalf("renamed: %v, last test = %+v", err, st.LastTest)
	}
	// Sent somewhere else, untested: the old test wasn't of these settings.
	moved := Input{Name: "Renamed", Settings: map[string]string{"url": other.URL}, Secrets: hook.Secrets}
	if st, err = e.m.Update(ctx, st.ID, moved); err != nil || st.LastTest != nil {
		t.Fatalf("new URL: %v, last test = %+v", err, st.LastTest)
	}
	// Tested again, then given another secret.
	if err := e.m.Test(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	resigned := Input{Name: "Renamed", Settings: moved.Settings, Secrets: map[string]string{"signingSecret": "xyz"}}
	if st, err = e.m.Update(ctx, st.ID, resigned); err != nil || st.LastTest != nil {
		t.Errorf("new secret: %v, last test = %+v", err, st.LastTest)
	}
}

func TestTestInputUsesStoredSecretsForAnId(t *testing.T) {
	ctx := context.Background()
	srv, got := receiver(t, 200, "")
	e := newEnv(t, "")
	st, _ := e.m.Create(ctx, Input{Kind: "webhook", Name: "Hook", Settings: map[string]string{"url": srv.URL}, Secrets: map[string]string{"signingSecret": "abc"}})
	if err := e.m.TestInput(ctx, st.ID, Input{Name: "Renamed", Settings: map[string]string{"url": srv.URL}}); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get(SignatureHeader) != Sign("abc", got.Body) {
		t.Errorf("signature = %q", got.Header.Get(SignatureHeader))
	}
	if err := e.m.TestInput(ctx, "", Input{Kind: "webhook", Name: "x", Settings: map[string]string{"url": srv.URL}}); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get(SignatureHeader) != "" {
		t.Error("an unsaved test used a stored secret")
	}
	if len(e.m.List()) != 1 {
		t.Error("testing saved a channel")
	}
}

func TestDelete(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "")
	st, _ := e.m.Create(ctx, Input{Kind: "webhook", Name: "Hook", Settings: map[string]string{"url": "http://a.example"}})
	if err := e.m.Delete(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	if rows, _ := e.store.NotificationChannels(ctx); len(rows) != 0 || len(e.m.List()) != 0 {
		t.Error("the channel is still there")
	}
	if err := e.m.Delete(ctx, st.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

// A misspelled secret is refused, not dropped: a webhook saved with "signingsecret"
// would otherwise look signed and send unsigned.
func TestUnknownSecretIsRefused(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "")
	_, err := e.m.Create(ctx, Input{Kind: "webhook", Name: "Hook", Settings: map[string]string{"url": "http://a.example"},
		Secrets: map[string]string{"signingsecret": "abc"}})
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Field != "signingsecret" {
		t.Fatalf("err = %v", err)
	}
}

// A stored secret goes only where it was entered for: a change to where a Channel connects
// needs its secrets entered again, for a test as for a save.
func TestStoredSecretsStayWithTheirEndpoint(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "")
	elsewhere, got := counter(t, nil)
	hook := Input{Kind: "webhook", Name: "Hook", Enabled: true, Settings: map[string]string{"url": "https://hooks.example.net/a"},
		Secrets: map[string]string{"headers": "Authorization: Bearer stored", "signingSecret": "stored"}}
	mail := Input{Kind: "email", Name: "Mail", Enabled: true,
		Settings: map[string]string{"host": "smtp.example.net", "port": "587", "username": "me", "fromAddress": "flowmon@example.net", "to": "me@example.net"},
		Secrets:  map[string]string{"password": "stored"}}
	for _, owner := range []string{"", "user-1"} {
		for _, in := range []Input{hook, mail} {
			if owner != "" && in.Kind == KindEmail {
				continue
			}
			st, err := e.m.CreateFor(ctx, owner, in)
			if err != nil {
				t.Fatal(err)
			}
			moves := map[string]map[string]string{"url": {"url": elsewhere.URL}}
			if in.Kind == KindEmail {
				moves = map[string]map[string]string{
					"host": {"host": "127.0.0.1"}, "port": {"port": "25"}, "security": {"security": "tls"}, "certificate": {"certificate": "skip"},
				}
			}
			for field, change := range moves {
				moved := in
				moved.Secrets = nil
				moved.Settings = maps.Clone(in.Settings)
				maps.Copy(moved.Settings, change)
				var inv *InvalidError
				if _, err := e.m.UpdateFor(ctx, owner, st.ID, moved); !errors.As(err, &inv) || !strings.Contains(inv.Msg, "again") {
					t.Errorf("%s %q: saving a new %s with the stored secrets: %v", in.Kind, owner, field, err)
				}
				if err := e.m.TestInputFor(ctx, owner, st.ID, moved); !errors.As(err, &inv) || !strings.Contains(inv.Msg, "again") {
					t.Errorf("%s %q: testing a new %s with the stored secrets: %v", in.Kind, owner, field, err)
				}
			}
			// The same endpoint keeps them.
			same := in
			same.Name, same.Secrets = "Renamed", nil
			if after, err := e.m.UpdateFor(ctx, owner, st.ID, same); err != nil || len(after.SecretsSet) != len(in.Secrets) {
				t.Errorf("%s %q: renaming: %+v, %v", in.Kind, owner, after, err)
			}
		}
	}
	if got.Load() != 0 {
		t.Errorf("the new endpoint got %d requests", got.Load())
	}
	// Entering them again, or clearing them, moves the Channel.
	st, err := e.m.Create(ctx, hook)
	if err != nil {
		t.Fatal(err)
	}
	moved := hook
	moved.Settings = map[string]string{"url": elsewhere.URL}
	moved.Secrets = map[string]string{"headers": "Authorization: Bearer new", "signingSecret": ""}
	if _, err := e.m.Update(ctx, st.ID, moved); err != nil {
		t.Errorf("moving with the secrets entered again: %v", err)
	}
}

// An ntfy Channel saved when its topic was a plain setting has the topic sealed on load,
// and keeps sending to it.
func TestStoredNtfyTopicIsSealedOnLoad(t *testing.T) {
	ctx := context.Background()
	srv, got := receiver(t, 200, "")
	e := newEnv(t, "")
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := e.store.PutNotificationChannel(ctx, flowstore.NotificationChannel{ID: "old", Kind: "ntfy", Name: "Phones", Enabled: true,
		Settings: `{"server":"` + srv.URL + `","topic":"old-topic"}`, Secrets: `{}`, Created: at, Updated: at}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Store: e.store, Box: e.box, Version: "test"})
	if err := m.Load(ctx); err != nil {
		t.Fatal(err)
	}
	st := m.List()[0]
	if _, ok := st.Settings["topic"]; ok || !slices.Contains(st.SecretsSet, "topic") {
		t.Errorf("status = %+v", st)
	}
	rows, err := e.store.NotificationChannels(ctx)
	if err != nil || len(rows) != 1 || strings.Contains(rows[0].Settings+rows[0].Secrets, "old-topic") {
		t.Errorf("stored = %+v, %v", rows, err)
	}
	if err := m.Test(ctx, "old"); err != nil || !strings.Contains(string(got.Body), `"topic":"old-topic"`) {
		t.Errorf("test: %v, sent %s", err, got.Body)
	}
}

// Scripts written when the ntfy topic was a setting still work: a topic sent in settings
// is taken as the secret, and counts as entered when the server changes.
func TestNtfyTopicInSettingsIsTakenAsTheSecret(t *testing.T) {
	ctx := context.Background()
	srv, got := receiver(t, 200, "")
	e := newEnv(t, "")
	st, err := e.m.Create(ctx, Input{Kind: "ntfy", Name: "Phones", Enabled: true, Settings: map[string]string{"server": srv.URL, "topic": "first"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Settings["topic"]; ok || !slices.Contains(st.SecretsSet, "topic") {
		t.Errorf("status = %+v", st)
	}
	if err := e.m.Test(ctx, st.ID); err != nil || !strings.Contains(string(got.Body), `"topic":"first"`) {
		t.Errorf("test: %v, sent %s", err, got.Body)
	}
	other, got2 := receiver(t, 200, "")
	if _, err := e.m.Update(ctx, st.ID, Input{Name: "Phones", Enabled: true, Settings: map[string]string{"server": other.URL, "topic": "second"}}); err != nil {
		t.Fatalf("moving with the topic in settings: %v", err)
	}
	if err := e.m.Test(ctx, st.ID); err != nil || !strings.Contains(string(got2.Body), `"topic":"second"`) {
		t.Errorf("test after the move: %v, sent %s", err, got2.Body)
	}
	// Sent both ways, it stays a mistake.
	_, err = e.m.Update(ctx, st.ID, Input{Name: "Phones", Settings: map[string]string{"server": other.URL, "topic": "a"}, Secrets: map[string]string{"topic": "b"}})
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Field != "topic" {
		t.Errorf("topic in both: %v", err)
	}
}

// A Channel whose secrets can't be decrypted, saved when its topic was a setting, doesn't
// show the topic among its settings.
func TestUndecryptableChannelHidesItsOldTopicSetting(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "")
	otherKey, err := secret.LoadOrCreate(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := otherKey.Seal("tk")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := e.store.PutNotificationChannel(ctx, flowstore.NotificationChannel{ID: "old", Kind: "ntfy", Name: "Phones", Enabled: true,
		Settings: `{"server":"https://ntfy.example","topic":"old-topic"}`, Secrets: `{"token":"` + sealed + `"}`, Created: at, Updated: at}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Store: e.store, Box: e.box, Version: "test"})
	if err := m.Load(ctx); err != nil {
		t.Fatal(err)
	}
	st := m.List()[0]
	if b, _ := json.Marshal(st); st.Problem == "" || strings.Contains(string(b), "old-topic") || st.Settings["server"] != "https://ntfy.example" {
		t.Errorf("status = %s", b)
	}
}

// Testing unsaved settings against a stored Channel keeps that Channel's kind.
func TestTestInputKeepsTheStoredKind(t *testing.T) {
	ctx := context.Background()
	srv, got := receiver(t, 200, "")
	e := newEnv(t, "")
	st, err := e.m.Create(ctx, Input{Kind: "webhook", Name: "Hook", Enabled: true, Settings: map[string]string{"url": srv.URL}, Secrets: map[string]string{"signingSecret": "s"}})
	if err != nil {
		t.Fatal(err)
	}
	err = e.m.TestInput(ctx, st.ID, Input{Kind: "ntfy", Name: "Hook", Settings: map[string]string{"server": srv.URL}, Secrets: map[string]string{"topic": "t"}})
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Field != "kind" || got.Body != nil {
		t.Errorf("err = %v, sent %s", err, got.Body)
	}
}
