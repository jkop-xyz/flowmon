package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/ownlog/ownlogtest"
)

// manualClock runs a timer when the test moves time past it.
type manualClock struct {
	now  time.Time
	f    func()
	at   time.Time
	done bool
}

func (c *manualClock) Now() time.Time { return c.now }
func (c *manualClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.f, c.at = f, c.now.Add(d)
	return func() bool { was := !c.done; c.done = true; return was }
}
func (c *manualClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
	if c.f != nil && !c.done && !c.now.Before(c.at) {
		c.done = true
		c.f()
	}
}

// Both the change and the automatic revert reach the audit log.
func TestLevelChangesAreAudited(t *testing.T) {
	ctx := context.Background()
	st, err := appstore.Open(ctx, appstore.Config{Driver: appstore.SQLite, Path: filepath.Join(t.TempDir(), "app.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	holder := &appstore.Holder{}
	holder.Set(st)

	clock := &manualClock{now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
	levels := ownlog.NewLevelSwitch(slog.LevelInfo, clock, levelAuditor(holder, ownlogtest.Logger(t)))
	levels.Set(slog.LevelDebug, 15*time.Minute, ownlog.Actor{UserID: "u1", Username: "admin", ClientIP: "192.0.2.10"})
	clock.advance(15 * time.Minute)
	if levels.Var.Level() != slog.LevelInfo {
		t.Fatal("the level did not go back after 15 minutes")
	}

	entries, err := st.ListAudit(ctx, appstore.AuditFilter{Action: "system:logs"})
	if err != nil || len(entries) != 2 {
		t.Fatalf("%d audit entries, %v", len(entries), err)
	}
	revert, set := entries[0], entries[1] // newest first
	if set.Username != "admin" || set.ClientIP != "192.0.2.10" || !strings.Contains(set.Summary, "DEBUG") || !strings.Contains(set.Summary, "until 2026-12-08T10:15:00Z") {
		t.Errorf("change entry: %+v", set)
	}
	if revert.Username != appstore.AuditSystem || !strings.Contains(revert.Summary, "reverted") || !strings.Contains(revert.Summary, "INFO") {
		t.Errorf("revert entry: %+v", revert)
	}
}

func TestSetupTokenIsPrintedAsOneLineInTheLogFormat(t *testing.T) {
	var text, js strings.Builder
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	printSetupToken(&text, "text", "tok-123", now)
	printSetupToken(&js, "json", "tok-123", now)
	if !strings.Contains(text.String(), "enter this setup token: tok-123\n") {
		t.Errorf("text: %q", text.String())
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(js.String()), &m); err != nil || m["setup_token"] != "tok-123" || strings.Count(js.String(), "\n") != 1 {
		t.Errorf("json: %q %v", js.String(), err)
	}
}

func openAudit(t *testing.T) (*appstore.Store, *appstore.Holder) {
	t.Helper()
	st, err := appstore.Open(context.Background(), appstore.Config{Driver: appstore.SQLite, Path: filepath.Join(t.TempDir(), "app.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	holder := &appstore.Holder{}
	holder.Set(st)
	return st, holder
}

func levelEntries(t *testing.T, st *appstore.Store) []string {
	t.Helper()
	es, err := st.ListAudit(context.Background(), appstore.AuditFilter{Action: "system:logs"})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i := len(es) - 1; i >= 0; i-- {
		out = append(out, es[i].Username+": "+es[i].Summary)
	}
	return out
}

// A level a restart ended gets its own audit entry at the next start, once.
func TestRestartThatEndsALevelIsAudited(t *testing.T) {
	ctx := context.Background()
	st, holder := openAudit(t)
	logger := ownlogtest.Logger(t)
	clock := &manualClock{now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
	levels := ownlog.NewLevelSwitch(slog.LevelInfo, clock, levelAuditor(holder, logger))
	levels.Set(slog.LevelDebug, time.Hour, ownlog.Actor{Username: "admin"})
	// Flowmon stops here, an hour early. The next start finds the change unreturned.
	auditLevelOnRestart(ctx, st, slog.LevelInfo, logger)
	auditLevelOnRestart(ctx, st, slog.LevelInfo, logger) // a second restart adds nothing
	got := levelEntries(t, st)
	if len(got) != 2 || !strings.Contains(got[0], "for 1h0m0s, until 2026-12-08T11:00:00Z") || got[1] != "system: log level DEBUG to INFO, a restart ended it (Flowmon starts at the configured level)" {
		t.Errorf("entries %q", got)
	}
}

func TestNoRestartEntryAfterARevertOrWhenTheLevelWasTheStartingOne(t *testing.T) {
	ctx := context.Background()
	st, holder := openAudit(t)
	logger := ownlogtest.Logger(t)
	clock := &manualClock{now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
	levels := ownlog.NewLevelSwitch(slog.LevelInfo, clock, levelAuditor(holder, logger))
	levels.Set(slog.LevelDebug, time.Minute, ownlog.Actor{Username: "admin"})
	clock.advance(time.Minute)
	auditLevelOnRestart(ctx, st, slog.LevelInfo, logger)
	if n := len(levelEntries(t, st)); n != 2 {
		t.Errorf("%d entries after a revert and a restart, want 2", n)
	}
	// Asking for 15 minutes of the level it already is says so, not "until restart".
	clock.advance(time.Second)
	levels.Set(slog.LevelInfo, 15*time.Minute, ownlog.Actor{Username: "admin"})
	got := levelEntries(t, st)
	if last := got[len(got)-1]; !strings.Contains(last, "15m0s requested") || strings.Contains(last, "until restart") {
		t.Errorf("entry %q", last)
	}
	// A new base after a restart with another FLOWMON_LOG_LEVEL: the last change left DEBUG, base is DEBUG.
	clock.advance(time.Second)
	levels.Set(slog.LevelDebug, 0, ownlog.Actor{Username: "admin"})
	before := len(levelEntries(t, st))
	auditLevelOnRestart(ctx, st, slog.LevelDebug, logger)
	if len(levelEntries(t, st)) != before {
		t.Error("an entry was written although the level it left is the one Flowmon starts with")
	}
}
