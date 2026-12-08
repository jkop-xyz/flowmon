package main

import (
	"context"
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
	if revert.Username != "" || !strings.Contains(revert.Summary, "reverted") || !strings.Contains(revert.Summary, "INFO") {
		t.Errorf("revert entry: %+v", revert)
	}
}
