package main

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
)

const levelAuditAction = "system:logs set-level"

// levelSummary says what a change did, with the real end of a timed one.
func levelSummary(c ownlog.Change) string {
	s := fmt.Sprintf("log level %s to %s", c.From, c.To)
	switch {
	case c.Reverted:
		return s + ", reverted after the time set"
	case !c.Until.IsZero():
		return s + fmt.Sprintf(", for %s, until %s", c.For, c.Until.UTC().Format(time.RFC3339))
	case c.For > 0:
		return s + fmt.Sprintf(", for %s requested, but this is the level Flowmon starts with, so there is nothing to go back from", c.For)
	}
	return s + ", until restart"
}

// levelAuditor writes every log level change, and the automatic revert, to the audit
// log. A change with no Actor is Flowmon's own timed revert.
func levelAuditor(holder *appstore.Holder, logger *slog.Logger) func(ownlog.Change) {
	return func(c ownlog.Change) {
		logger.Info("log level changed", "from", c.From.String(), "to", c.To.String(), "until", c.Until, "reverted", c.Reverted, "by", c.Actor.Username)
		st := holder.Usable()
		if st == nil {
			logger.Warn("the log level change could not be written to the audit log: the App Store is unavailable")
			return
		}
		e := appstore.AuditEntry{At: c.At, UserID: c.Actor.UserID, Username: c.Actor.Username, TokenID: c.Actor.TokenID, TokenName: c.Actor.TokenName,
			ClientIP: c.Actor.ClientIP, Action: levelAuditAction, TargetKind: "system-logs", Target: "level", Summary: levelSummary(c)}
		if c.Reverted {
			e.Username = appstore.AuditSystem
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := st.AppendAudit(ctx, e); err != nil {
			logger.Error("writing the audit log", "action", levelAuditAction, "err", err)
		}
	}
}

var levelChange = regexp.MustCompile(`^log level (\w+) to (\w+)`)

// auditLevelOnRestart writes the entry for a level that a restart ended: the newest
// level change in the audit log left the level away from the one Flowmon started with
// this time, and nothing returned it. Flowmon always starts at FLOWMON_LOG_LEVEL, so a
// timed change cut short by a restart, and an "until restart" one, both end here.
func auditLevelOnRestart(ctx context.Context, st *appstore.Store, base slog.Level, logger *slog.Logger) {
	entries, err := st.ListAudit(ctx, appstore.AuditFilter{Action: levelAuditAction, Limit: 1})
	if err != nil || len(entries) == 0 {
		if err != nil {
			logger.Warn("reading the audit log for the last log level change", "err", err)
		}
		return
	}
	last := entries[0]
	m := levelChange.FindStringSubmatch(last.Summary)
	if m == nil || strings.Contains(last.Summary, "reverted") || strings.Contains(last.Summary, "restart ended") {
		return
	}
	var left slog.Level
	if left.UnmarshalText([]byte(m[2])) != nil || left == base {
		return
	}
	e := appstore.AuditEntry{At: time.Now(), Username: appstore.AuditSystem, Action: levelAuditAction, TargetKind: "system-logs", Target: "level",
		Summary: fmt.Sprintf("log level %s to %s, a restart ended it (Flowmon starts at the configured level)", left, base)}
	if err := st.AppendAudit(ctx, e); err != nil {
		logger.Error("writing the audit log", "action", levelAuditAction, "err", err)
	}
}
