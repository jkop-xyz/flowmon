package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// retryLogEngine opens the Log Store's engine again every 30 seconds until it opens, for
// an external engine that was down at start. Until then the Queue refuses lines and the
// senders retry.
func retryLogEngine(ctx context.Context, logger *slog.Logger, r *logstore.Router, open func(context.Context) (logstore.Engine, error), opened func()) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		e, err := open(ctx)
		if err != nil {
			continue
		}
		r.SetActive(e)
		logger.Info("the Log Store is open again")
		opened()
		return
	}
}

// newLogMover moves the Log Store between engines (ADR 0010, #225).
func newLogMover(ledger storemove.Ledger, r *logstore.Router, open func(context.Context, string) (logstore.Engine, error),
	conns *storeengine.Connections, holder *appstore.Holder, logger *slog.Logger) *storemove.Mover {
	// Dropping every day of the DuckDB file frees its space (each DropDay checkpoints),
	// and ClickHouse frees a dropped partition itself, so nothing is left to discard.
	return newMover("logs", "Log Store", logstore.MoveSubject{Router: r, Opener: open}, ledger, conns, holder, logger)
}

// newMover builds the Mover of one store: the audit entry for the switch it makes by itself,
// and the engine names it uses in words are the same for every store.
func newMover(name, label string, subject storemove.Subject, ledger storemove.Ledger,
	conns *storeengine.Connections, holder *appstore.Holder, logger *slog.Logger) *storemove.Mover {
	describe := func(id string) string {
		if id == storemove.Builtin {
			return "DuckDB"
		}
		list, err := conns.List(context.Background())
		if err == nil {
			for _, c := range list {
				if c.ID == id {
					if e, ok := conns.Registry().Engine(c.Engine); ok {
						return e.Label + " (" + c.Name + ")"
					}
				}
			}
		}
		return id
	}
	return storemove.New(name, storemove.Options{
		Subject: subject,
		Ledger:  ledger, Label: label, Describe: describe, Logger: logger,
		Exists: func(ctx context.Context, id string) bool { return id == storemove.Builtin || conns.Exists(ctx, id) },
		Audit: func(summary string) {
			s := holder.Get()
			if s == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.AppendAudit(ctx, appstore.AuditEntry{At: time.Now().UTC(), Username: appstore.AuditSystem,
				Action: "settings:write switch", TargetKind: "storage/moves", Target: name, Summary: summary}); err != nil {
				logger.Error("writing the audit log", "err", err)
			}
		},
	})
}
