package flowdata_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

func TestKeepTrying(t *testing.T) {
	refused, busy, away := errors.New("refused"), errors.New("busy"), errors.New("away")
	trouble := func(err error) flowdata.Trouble {
		switch err {
		case busy:
			return flowdata.Busy
		case away:
			return flowdata.Away
		}
		return flowdata.Refused
	}
	// run fails with err until the engine has been in trouble for heal.
	run := func(ctx context.Context, err error, heal time.Duration) (took time.Duration, out error) {
		start := time.Now()
		out = flowdata.KeepTrying(ctx, trouble, func() error {
			if time.Since(start) >= heal {
				return nil
			}
			return err
		})
		return time.Since(start), out
	}
	synctest.Test(t, func(t *testing.T) {
		if took, err := run(t.Context(), refused, time.Hour); err != refused || took != 0 {
			t.Errorf("refused rows: %v after %v, want them given up at once", err, took)
		}
		if took, err := run(t.Context(), busy, 5*time.Minute); err != nil || took > 6*time.Minute {
			t.Errorf("busy for 5 minutes: %v after %v, want success soon after", err, took)
		}
		if took, err := run(t.Context(), busy, 24*time.Hour); err != busy || took > 11*time.Minute {
			t.Errorf("busy for ever: %v after %v, want the rows given up after BusyFor", err, took)
		}
		if _, err := run(t.Context(), away, 24*time.Hour); err != nil {
			t.Errorf("away for a day: %v, want success", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if took, err := run(ctx, away, 24*time.Hour); err != away || took != time.Minute {
			t.Errorf("a context that ends: %v after %v", err, took)
		}
	})
}
