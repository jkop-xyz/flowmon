package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
)

// levelAuditor writes every log level change, and the automatic revert, to the audit
// log. A change with no Actor is Flowmon's own timed revert.
func levelAuditor(holder *appstore.Holder, logger *slog.Logger) func(ownlog.Change) {
	return func(c ownlog.Change) {
		summary := fmt.Sprintf("log level %s to %s", c.From, c.To)
		switch {
		case c.Reverted:
			summary += ", reverted after the time set"
		case !c.Until.IsZero():
			summary += ", until " + c.Until.UTC().Format(time.RFC3339)
		default:
			summary += ", until restart"
		}
		logger.Info("log level changed", "from", c.From.String(), "to", c.To.String(), "until", c.Until, "reverted", c.Reverted, "by", c.Actor.Username)
		st := holder.Usable()
		if st == nil {
			logger.Warn("the log level change could not be written to the audit log: the App Store is unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := st.AppendAudit(ctx, appstore.AuditEntry{
			At: c.At, UserID: c.Actor.UserID, Username: c.Actor.Username, TokenID: c.Actor.TokenID, TokenName: c.Actor.TokenName,
			ClientIP: c.Actor.ClientIP, Action: "system:logs set-level", TargetKind: "system-logs", Target: "level", Summary: summary,
		}); err != nil {
			logger.Error("writing the audit log", "action", "system:logs set-level", "err", err)
		}
	}
}
