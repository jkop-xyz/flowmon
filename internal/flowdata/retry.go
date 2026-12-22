package flowdata

import (
	"context"
	"log/slog"
	"time"
)

// Trouble says what the error of a write means for writing the same rows again.
type Trouble uint8

const (
	// Refused: the engine won't take these rows, so trying again doesn't help.
	Refused Trouble = iota
	// Busy: the engine answers but couldn't write now. It may be the rows, so this is
	// tried again for BusyFor only.
	Busy
	// Away: the engine doesn't answer, which has nothing to do with the rows.
	Away
)

// BusyFor is how long KeepTrying goes on while the engine answers and still fails. After
// it the rows are given up, so a batch that can never be written doesn't hold up the
// ones behind it for ever.
const BusyFor = 10 * time.Minute

// RetryWait is how long KeepTrying waits after the first failure. Each wait is twice the one
// before, up to maxRetryWait. Tests shorten it.
var RetryWait = time.Second

const maxRetryWait = 30 * time.Second

// KeepTrying calls try until it succeeds, until ctx ends, or until trouble says that its
// error isn't worth another try. It returns the last error of try. try must leave nothing
// behind when it fails, or be safe to repeat.
func KeepTrying(ctx context.Context, trouble func(error) Trouble, try func() error) error {
	wait := RetryWait
	var busySince time.Time
	for {
		err := try()
		if err == nil || ctx.Err() != nil {
			return err
		}
		switch trouble(err) {
		case Refused:
			return err
		case Busy:
			if busySince.IsZero() {
				busySince = time.Now()
			}
			if time.Since(busySince) >= BusyFor {
				return err
			}
		case Away:
			busySince = time.Time{}
		}
		slog.Warn("the Flow Store can't take Flows now; they wait and are tried again", "in", wait, "err", err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait = min(2*wait, maxRetryWait)
	}
}
