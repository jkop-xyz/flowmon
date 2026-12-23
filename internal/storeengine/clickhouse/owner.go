package clickhouse

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// How the ownership claim works. A claim is a row in an owner table that its holder
// refreshes every Beat; a row older than Stale is dead. Variables so tests can shorten
// them.
var (
	Beat  = 5 * time.Second
	Stale = 15 * time.Second
)

// Owner is one Flowmon's claim on a database for one kind of store (ADR 0010): an engine
// keeps counters and caches in its process, so a second Flowmon writing to the same
// database would corrupt them. The claim is a row in the store's owner table. The earliest
// live claim owns the database, and the owner refreshes its row (the heartbeat) so a
// crashed Flowmon's claim goes stale and a restart gets in.
type Owner struct {
	conn  driver.Conn
	table string // qualified owner table
	// label prefixes errors, such as "log store".
	label string
	// inUse and lost are returned when another Flowmon holds the database, or took it over.
	inUse, lost error

	instance string
	claimed  int64 // microseconds, the server's clock when the claim was made
	lostFlag atomic.Bool
	// holding is set once the claim has succeeded; before that the heartbeat only keeps the
	// claim fresh while it waits its turn.
	holding atomic.Bool
	// answered is when the server last answered the heartbeat.
	answered  atomic.Pointer[time.Time]
	stopBeat  chan struct{}
	beatDone  chan struct{}
	stopOnce  sync.Once
	closeOnce sync.Once
}

// NewOwner prepares a claim on db's owner table (named table, created if missing). It
// does nothing on the server until Claim. conn is the connection the claim writes with,
// which must outlive the Owner. It should be the claim's own: a heartbeat that waits for a
// connection others hold would lose the claim, and pass for a server that is gone (Patient).
// inUse and lost are the errors Claim and Err return.
func NewOwner(conn driver.Conn, db, table, label string, inUse, lost error) *Owner {
	var id [6]byte
	_, _ = rand.Read(id[:])
	return &Owner{conn: conn, table: "`" + db + "`." + table, label: label, inUse: inUse, lost: lost, instance: hex.EncodeToString(id[:])}
}

// Instance names this process in the owner table, and in the names of its scratch tables.
func (o *Owner) Instance() string { return o.instance }

// Table is the qualified owner table.
func (o *Owner) Table() string { return o.table }

// Claim makes this process the owner of the database. It writes its row, then looks at
// the live rows: the one with the earliest claim, ties by instance, owns the database. A
// process that isn't first keeps its row fresh and waits for the first to go stale, up to
// twice Stale. It fails with the inUse error if one is still alive.
func (o *Owner) Claim(ctx context.Context) error {
	if err := o.conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+o.table+` (
		instance String, claimed DateTime64(6, 'UTC'), beat DateTime64(6, 'UTC'), released UInt8
	) ENGINE = ReplacingMergeTree(beat) ORDER BY instance TTL toDateTime(beat) + INTERVAL 1 DAY`); err != nil {
		return fmt.Errorf("%s owner: %w", o.label, err)
	}
	if err := o.conn.Exec(ctx, `INSERT INTO `+o.table+` (instance, claimed, beat, released) SELECT ?, now64(6, 'UTC'), now64(6, 'UTC'), 0`, o.instance); err != nil {
		return fmt.Errorf("%s owner: %w", o.label, err)
	}
	if err := o.conn.QueryRow(ctx, `SELECT toUnixTimestamp64Micro(min(claimed)) FROM `+o.table+` WHERE instance = ?`, o.instance).Scan(&o.claimed); err != nil {
		return fmt.Errorf("%s owner: %w", o.label, err)
	}
	o.stopBeat, o.beatDone = make(chan struct{}), make(chan struct{})
	go o.heartbeat()
	deadline := time.Now().Add(2 * Stale)
	for {
		first, err := o.firstOwner(ctx)
		if err != nil {
			return fmt.Errorf("%s owner: %w", o.label, err)
		}
		if first == o.instance {
			o.holding.Store(true)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w (instance %s)", o.inUse, first)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(Beat, time.Second)):
		}
	}
}

// firstOwner is the live instance with the earliest claim.
func (o *Owner) firstOwner(ctx context.Context) (string, error) {
	var first string
	err := o.conn.QueryRow(ctx, `SELECT instance FROM `+o.table+` GROUP BY instance
		HAVING argMax(released, beat) = 0 AND max(beat) > now64(6, 'UTC') - toIntervalMicrosecond(toInt64(?))
		ORDER BY min(claimed), instance LIMIT 1`, Stale.Microseconds()).Scan(&first)
	return first, err
}

func (o *Owner) beat(ctx context.Context, released uint8) error {
	return o.conn.Exec(ctx, `INSERT INTO `+o.table+` (instance, claimed, beat, released) SELECT ?, fromUnixTimestamp64Micro(toInt64(?), 'UTC'), now64(6, 'UTC'), ?`,
		o.instance, o.claimed, released)
}

// heartbeat refreshes the claim, and notices when another Flowmon has taken over.
func (o *Owner) heartbeat() {
	defer close(o.beatDone)
	t := time.NewTicker(Beat)
	defer t.Stop()
	for {
		select {
		case <-o.stopBeat:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), Stale)
		err := o.beat(ctx, 0)
		var answer *ch.Exception
		if err == nil || errors.As(err, &answer) || o.pong() {
			now := time.Now()
			o.answered.Store(&now)
		}
		if err == nil {
			if first, err := o.firstOwner(ctx); err == nil && first != o.instance && o.holding.Load() {
				o.lostFlag.Store(true)
			}
		}
		cancel()
	}
}

// pong asks for the least a server can answer. One that is slow to store the claim's row,
// because its disk is busy, isn't gone.
func (o *Owner) pong() bool {
	ctx, cancel := context.WithTimeout(context.Background(), answerWithin)
	defer cancel()
	return o.conn.Ping(ctx) == nil
}

// silentSince is how long the server has left the heartbeat without an answer, counting
// from began at the earliest.
func (o *Owner) silentSince(began time.Time) time.Duration {
	if at := o.answered.Load(); at != nil && at.After(began) {
		began = *at
	}
	return time.Since(began)
}

// StopHeartbeat stops refreshing the claim.
func (o *Owner) StopHeartbeat() {
	o.stopOnce.Do(func() {
		close(o.stopBeat)
		<-o.beatDone
	})
}

// Lost reports whether another Flowmon has taken the database over.
func (o *Owner) Lost() bool { return o.lostFlag.Load() }

// Err is the lost error when another Flowmon has taken the database over, else nil.
func (o *Owner) Err() error {
	if o.lostFlag.Load() {
		return o.lost
	}
	return nil
}

// Release stops the heartbeat and marks the claim released, so the next Flowmon gets in
// at once.
func (o *Owner) Release() {
	o.closeOnce.Do(func() {
		if o.stopBeat != nil {
			o.StopHeartbeat()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = o.beat(ctx, 1)
			cancel()
		}
	})
}
