package clickhousetest

import (
	"context"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// Busy keeps the partitions of a table in the database of v busy for a few seconds with a
// mutation that changes nothing: a statement that replaces or drops one waits meanwhile. The
// table needs a few rows, and column must not be part of its key. It returns when the
// mutation runs; done says whether it has ended.
func Busy(t testing.TB, v storeengine.Values, table, column string) (done func() bool) {
	t.Helper()
	conn := Open(t, v)
	ctx := context.Background()
	db := v[clickhouse.Database]
	where := ""
	for _, d := range []string{"0.21", "0.22", "0.23", "0.24"} { // a call may take 3 seconds a block
		where += " AND sleepEachRow(" + d + ") = 0"
	}
	if err := conn.Exec(ctx, "ALTER TABLE `"+db+"`.`"+table+"` UPDATE `"+column+"` = `"+column+"` WHERE 1"+where+" SETTINGS mutations_sync = 0"); err != nil {
		t.Fatal(err)
	}
	count := func(q string) (n uint64) {
		if err := conn.QueryRow(ctx, q, db, table).Scan(&n); err != nil {
			t.Error(err)
		}
		return n
	}
	for end := time.Now().Add(10 * time.Second); count(`SELECT count() FROM system.merges WHERE database = ? AND table = ? AND is_mutation`) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the mutation doesn't start")
		}
	}
	return func() bool {
		return count(`SELECT count() FROM system.mutations WHERE database = ? AND table = ? AND NOT is_done`) == 0
	}
}

// AwaitSwap waits until the server runs a statement that replaces or drops a partition of
// the database of v.
func AwaitSwap(t testing.TB, v storeengine.Values) {
	t.Helper()
	conn := Open(t, v)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var n uint64
		if err := conn.QueryRow(context.Background(), `SELECT count() FROM system.processes WHERE query_kind = 'Alter' AND position(query, ' PARTITION ID ') > 0 AND position(query, ?) > 0`, v[clickhouse.Database]).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("no swap waits")
		}
	}
}
