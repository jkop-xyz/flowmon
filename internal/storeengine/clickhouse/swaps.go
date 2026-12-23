package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// A swap is a statement that replaces or drops a partition. The server lets it wait for a
// merge or a mutation of that partition, normally for milliseconds and for about 2 minutes at
// most, and carries it out even when the client that sent it is gone. What is written to the
// partition meanwhile goes with the old rows. So after a swap that got no answer, nothing may
// write to its partition until SwapRunning says the server is done with it.

// SwapWait is how long EndSwaps waits for the swaps of an earlier run. A variable so tests
// can shorten it.
var SwapWait = 3 * time.Minute

// swapPoll is how long EndSwaps waits before it asks again.
const swapPoll = 250 * time.Millisecond

// Answered says whether err is the server's own answer, which ends the statement. After any
// other error the server may still be running it.
func Answered(err error) bool {
	var answer *ch.Exception
	return errors.As(err, &answer)
}

// SwapRunning says whether the server is running a swap whose text has mention in it. A
// user sees only their own statements, which is enough: Flowmon sent it.
func SwapRunning(ctx context.Context, conn driver.Conn, mention string) (bool, error) {
	var n uint64
	err := conn.QueryRow(ctx, `SELECT count() FROM system.processes WHERE query_kind = 'Alter' AND position(query, ?) > 0
		AND (position(query, ' REPLACE PARTITION ') > 0 OR position(query, ' DROP PARTITION ') > 0)`, mention).Scan(&n)
	return n > 0, err
}

// EndSwaps waits until the server runs no swap of a table of db, for an Open: a run that
// ended a moment ago may have left one. It fails after SwapWait, because what is written
// before that swap is done would be lost. label prefixes the error, such as "log store".
// Drop the staging tables first: a swap that reaches the server later then finds no table.
func EndSwaps(ctx context.Context, conn driver.Conn, db, label string) error {
	for deadline := time.Now().Add(SwapWait); ; {
		running, err := SwapRunning(ctx, conn, "`"+db+"`.")
		if err != nil {
			return fmt.Errorf("%s: looking for statements of an earlier run: %w", label, err)
		}
		if !running {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: the ClickHouse server is still replacing a day of database %s for an earlier run of Flowmon, after %s; what is stored before it is done would be lost, so Flowmon will try again later", label, db, SwapWait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(swapPoll):
		}
	}
}
