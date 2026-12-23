package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	flowclickhouse "github.com/jkop-xyz/flowmon/internal/flowdata/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// flowDataOpener opens the engine that holds Flow Data: the built-in DuckDB, which lives in
// the Flow Store's file next to the state and is closed with it, or an external engine
// from a saved connection. Only ClickHouse can hold Flow Data.
func flowDataOpener(builtin flowdata.Store, conns *storeengine.Connections) func(context.Context, string) (*flowdata.Side, error) {
	return func(ctx context.Context, id string) (*flowdata.Side, error) {
		if id == storemove.Builtin {
			return &flowdata.Side{Store: builtin}, nil
		}
		name, v, err := conns.Values(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", id, err)
		}
		if name != "clickhouse" {
			return nil, fmt.Errorf("connection %q: engine %q can't hold Flow Data", id, name)
		}
		s, err := flowclickhouse.Open(ctx, v)
		if err != nil {
			return nil, err
		}
		return &flowdata.Side{Store: s, Closer: s.Close}, nil
	}
}

// retryFlowEngine opens Flow Data's engine again every 30 seconds until it opens, for an
// external engine that was down at start. Until then every read and write fails with the
// reason, and the Exporters' Flows are not stored.
func retryFlowEngine(ctx context.Context, logger *slog.Logger, r *flowdata.Router, open func(context.Context) (*flowdata.Side, error)) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s, err := open(ctx)
		if err != nil {
			continue
		}
		r.SetActive(s)
		logger.Info("the Flow Store's engine is open again")
		return
	}
}

// newFlowMover moves Flow Data between engines (ADR 0010, #235). dir is where it may keep a
// file while it copies a busy day.
func newFlowMover(ledger storemove.Ledger, r *flowdata.Router, open func(context.Context, string) (*flowdata.Side, error),
	conns *storeengine.Connections, holder *appstore.Holder, logger *slog.Logger, dir string, busy func() error) *storemove.Mover {
	return newMover("flows", "Flow Store", flowdata.MoveSubject{Router: r, Opener: open, Busy: busy, Dir: dir}, ledger, conns, holder, logger)
}
