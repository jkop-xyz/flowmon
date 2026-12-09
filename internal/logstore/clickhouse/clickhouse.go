// Package clickhouse is the Log Store engine on an external ClickHouse server (ADR 0010):
// one MergeTree table partitioned by UTC day, so retention drops whole partitions, and
// numbered migrations that refuse a newer schema, like the DuckDB engine.
//
// One Flowmon writes to a database. Arrival ids come from a counter this process keeps,
// so two Flowmons sharing a database would hand out the same ids.
package clickhouse

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// Engine is the ClickHouse Log Store engine.
type Engine struct {
	// read serves queries and write serves inserts, drops, imports and deletes. They are
	// separate pools, so a few slow reads can never starve a write of a connection: the
	// Queue drops a batch whose Append fails.
	read, write driver.Conn
	// db is the database name, which chconn.Open has checked is a plain identifier.
	db string

	// instance names this process in the owner table.
	instance string
	claimed  int64 // microseconds, the server's clock when the claim was made
	// lost is set when another Flowmon has taken the database over.
	lost atomic.Bool
	// holding is set once the claim has succeeded; before that the heartbeat only keeps the
	// claim fresh while it waits its turn.
	holding   atomic.Bool
	stopBeat  chan struct{}
	beatDone  chan struct{}
	closeOnce sync.Once
	stopOnce  sync.Once

	// writeMu serialises appends, imports and drops, so arrival ids reach the table in order.
	writeMu sync.Mutex
	nextID  atomic.Uint64
	// committed is the highest id whose batch has been written.
	committed atomic.Uint64
}

var (
	_ logstore.Engine       = (*Engine)(nil)
	_ logstore.SourcePruner = (*Engine)(nil)
)

// ErrInUse means another Flowmon holds the database. One Flowmon writes to a Log Store
// database: arrival ids come from a counter in the process, and retention drops days.
var ErrInUse = errors.New("logstore: another Flowmon is using this ClickHouse database")

// ErrLostOwnership means another Flowmon took the database over while this one was too
// slow to keep its claim, so this engine stopped writing.
var ErrLostOwnership = errors.New("logstore: another Flowmon took over this ClickHouse database")

// readLimit is the server-side time limit of a read, in seconds. It backstops calls that
// have no deadline of their own, such as the Keeper's and the journal rebuild's.
const readLimit = 300

// How the ownership claim works. A claim is a row in logstore_owner that its holder
// refreshes every ownerBeat; a row older than ownerStale is dead. Variables so tests can
// shorten them.
var (
	ownerBeat  = 5 * time.Second
	ownerStale = 15 * time.Second
)

// Open connects with v (settings that storeengine's ClickHouse Engine().Resolve accepted),
// creates the database if it is missing, claims it, and applies pending migrations. It
// waits up to twice ownerStale for another Flowmon's claim to die, so a restart after a
// crash gets in, and fails with ErrInUse if one is still alive. It closes its connections
// when it fails.
func Open(ctx context.Context, v storeengine.Values) (*Engine, error) {
	read, err := chconn.Open(v)
	if err != nil {
		return nil, fmt.Errorf("opening log store: %w", err)
	}
	write, err := chconn.Open(v)
	if err != nil {
		read.Close()
		return nil, fmt.Errorf("opening log store: %w", err)
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	e := &Engine{read: read, write: write, db: v[chconn.Database], instance: hex.EncodeToString(id[:])}
	if err := e.init(ctx); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

func (e *Engine) init(ctx context.Context) error {
	// CREATE DATABASE needs a right a user who works only inside it may lack, so look first.
	var exists uint64
	if err := e.write.QueryRow(ctx, `SELECT count() FROM system.databases WHERE name = ?`, e.db).Scan(&exists); err != nil {
		return fmt.Errorf("log store: %w", err)
	}
	if exists == 0 {
		if err := e.write.Exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+e.db+"`"); err != nil {
			return fmt.Errorf("log store: creating database %s: %w", e.db, err)
		}
	}
	if err := e.claim(ctx); err != nil {
		return err
	}
	if err := e.migrate(ctx); err != nil {
		return err
	}
	var top uint64
	if err := e.write.QueryRow(ctx, `SELECT max(id) FROM `+e.table()).Scan(&top); err != nil {
		return fmt.Errorf("log store: reading the newest id: %w", err)
	}
	e.nextID.Store(top)
	e.committed.Store(top)
	return e.dropStaging(ctx)
}

// dropStaging removes the staging tables of imports that a crash left behind. Only the
// owner of the database runs it.
func (e *Engine) dropStaging(ctx context.Context) error {
	rows, err := e.write.Query(ctx, `SELECT name FROM system.tables WHERE database = ? AND startsWith(name, 'log_lines_import_')`, e.db)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	for _, n := range names {
		if err := e.write.Exec(ctx, "DROP TABLE IF EXISTS `"+e.db+"`.`"+n+"` SYNC"); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) owner() string { return "`" + e.db + "`.logstore_owner" }

// claim makes this process the owner of the database. It writes its row, then looks at
// the live rows: the one with the earliest claim, ties by instance, owns the database. A
// process that isn't first keeps its row fresh and waits for the first to go stale, up to
// twice ownerStale.
func (e *Engine) claim(ctx context.Context) error {
	if err := e.write.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+e.owner()+` (
		instance String, claimed DateTime64(6, 'UTC'), beat DateTime64(6, 'UTC'), released UInt8
	) ENGINE = ReplacingMergeTree(beat) ORDER BY instance TTL toDateTime(beat) + INTERVAL 1 DAY`); err != nil {
		return fmt.Errorf("log store owner: %w", err)
	}
	if err := e.write.Exec(ctx, `INSERT INTO `+e.owner()+` (instance, claimed, beat, released) SELECT ?, now64(6, 'UTC'), now64(6, 'UTC'), 0`, e.instance); err != nil {
		return fmt.Errorf("log store owner: %w", err)
	}
	if err := e.write.QueryRow(ctx, `SELECT toUnixTimestamp64Micro(min(claimed)) FROM `+e.owner()+` WHERE instance = ?`, e.instance).Scan(&e.claimed); err != nil {
		return fmt.Errorf("log store owner: %w", err)
	}
	e.stopBeat, e.beatDone = make(chan struct{}), make(chan struct{})
	go e.heartbeat()
	deadline := time.Now().Add(2 * ownerStale)
	for {
		first, err := e.firstOwner(ctx)
		if err != nil {
			return fmt.Errorf("log store owner: %w", err)
		}
		if first == e.instance {
			e.holding.Store(true)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w (instance %s)", ErrInUse, first)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(ownerBeat, time.Second)):
		}
	}
}

// firstOwner is the live instance with the earliest claim.
func (e *Engine) firstOwner(ctx context.Context) (string, error) {
	var first string
	err := e.write.QueryRow(ctx, `SELECT instance FROM `+e.owner()+` GROUP BY instance
		HAVING argMax(released, beat) = 0 AND max(beat) > now64(6, 'UTC') - toIntervalMicrosecond(toInt64(?))
		ORDER BY min(claimed), instance LIMIT 1`, ownerStale.Microseconds()).Scan(&first)
	return first, err
}

func (e *Engine) beat(ctx context.Context, released uint8) error {
	return e.write.Exec(ctx, `INSERT INTO `+e.owner()+` (instance, claimed, beat, released) SELECT ?, fromUnixTimestamp64Micro(toInt64(?), 'UTC'), now64(6, 'UTC'), ?`,
		e.instance, e.claimed, released)
}

// heartbeat refreshes the claim, and notices when another Flowmon has taken over.
func (e *Engine) heartbeat() {
	defer close(e.beatDone)
	t := time.NewTicker(ownerBeat)
	defer t.Stop()
	for {
		select {
		case <-e.stopBeat:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), ownerStale)
		if err := e.beat(ctx, 0); err == nil {
			if first, err := e.firstOwner(ctx); err == nil && first != e.instance && e.holding.Load() {
				e.lost.Store(true)
			}
		}
		cancel()
	}
}

// stopHeartbeat stops refreshing the claim.
func (e *Engine) stopHeartbeat() {
	e.stopOnce.Do(func() {
		close(e.stopBeat)
		<-e.beatDone
	})
}

// owned fails when another Flowmon has taken the database over.
func (e *Engine) owned() error {
	if e.lost.Load() {
		return ErrLostOwnership
	}
	return nil
}

// Name is "clickhouse".
func (e *Engine) Name() string { return "clickhouse" }

// Close releases the claim and closes the connections.
func (e *Engine) Close() error {
	e.closeOnce.Do(func() {
		if e.stopBeat != nil {
			e.stopHeartbeat()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = e.beat(ctx, 1)
			cancel()
		}
		e.read.Close()
		e.write.Close()
	})
	return nil
}

func (e *Engine) table() string        { return "`" + e.db + "`.log_lines" }
func (e *Engine) importTable() string  { return "`" + e.db + "`.log_lines_import_" + e.instance }
func (e *Engine) migrations() string   { return "`" + e.db + "`.logstore_migrations" }
func partitionID(day time.Time) string { return logstore.Day(day).Format("20060102") }

// logLinesDDL is migration 1. The table is partitioned by UTC day. It is ordered by time,
// then arrival id: the Logs page asks for the newest lines first, and a time-ordered table
// answers that by reading the newest rows and stopping, where a table ordered by Data
// Source and host sorts every match. Filters on source, host and the other columns scan
// low-cardinality columns, which is cheap (ADR 0010 has the measurements). The skip
// indexes are: id, so Tail skips what it has seen; trigrams of the lowercased message, so
// a rare Text search skips most granules; and blooms for trace and span ids.
const logLinesDDL = `CREATE TABLE IF NOT EXISTS %s (
	id UInt64,
	time DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD),
	received DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD),
	source LowCardinality(String),
	sender LowCardinality(String),
	host LowCardinality(String),
	app LowCardinality(String),
	unit LowCardinality(String),
	container LowCardinality(String),
	severity UInt8,
	message String CODEC(ZSTD(3)),
	fields Map(String, String),
	trace_id String,
	span_id String,
	INDEX idx_id id TYPE minmax GRANULARITY 1,
	INDEX idx_message lowerUTF8(message) TYPE ngrambf_v1(3, 32768, 2, 0) GRANULARITY 1,
	INDEX idx_trace trace_id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_span span_id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(time)
ORDER BY (time, id)`

// migrations are applied in order and recorded in logstore_migrations. Never edit an
// applied migration; add a new one.
//
// Every statement of a migration must be safe to run again: the version is recorded after
// the statements, so a crash between the two makes the next Open run them a second time.
// Use CREATE TABLE IF NOT EXISTS, ADD COLUMN IF NOT EXISTS and the like.
var migrations = []func(e *Engine) []string{
	func(e *Engine) []string {
		return []string{fmt.Sprintf(logLinesDDL, e.table())}
	},
}

func (e *Engine) migrate(ctx context.Context) error {
	if err := e.write.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+e.migrations()+
		` (version UInt32, applied_at DateTime64(6, 'UTC')) ENGINE = MergeTree ORDER BY version`); err != nil {
		return fmt.Errorf("log store migrations: %w", err)
	}
	var current uint32
	if err := e.write.QueryRow(ctx, `SELECT max(version) FROM `+e.migrations()).Scan(&current); err != nil {
		return fmt.Errorf("log store migrations: %w", err)
	}
	if int(current) > len(migrations) {
		return fmt.Errorf("log store is at schema version %d, newer than this Flowmon (%d); upgrade Flowmon", current, len(migrations))
	}
	for v := int(current) + 1; v <= len(migrations); v++ {
		for _, stmt := range migrations[v-1](e) {
			if err := e.write.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("log store migration %d: %w", v, err)
			}
		}
		if err := e.write.Exec(ctx, `INSERT INTO `+e.migrations()+` (version, applied_at) VALUES (?, now64(6, 'UTC'))`, uint32(v)); err != nil {
			return fmt.Errorf("log store migration %d: %w", v, err)
		}
	}
	return nil
}

// SchemaVersion returns the applied schema version.
func (e *Engine) SchemaVersion(ctx context.Context) (int, error) {
	var v uint32
	err := e.read.QueryRow(e.rctx(ctx), `SELECT max(version) FROM `+e.migrations()).Scan(&v)
	return int(v), err
}

// ClickHouse's DateTime64 holds 1900-01-01 to 2299-12-31.
var (
	minTime = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2299, 12, 31, 23, 59, 59, 999999000, time.UTC)
	// noReceived stands for a zero Received, which DateTime64 can't hold.
	noReceived = minTime
)

// norm cuts the times to the microseconds the table keeps, before anything reads them:
// a time before 1970 with a fraction of a microsecond would otherwise round into the
// next day.
func norm(l logstore.LogLine) logstore.LogLine {
	l.Time, l.Received = l.Time.UTC().Truncate(time.Microsecond), l.Received.UTC().Truncate(time.Microsecond)
	return l
}

func validate(l logstore.LogLine) error {
	if l.Time.IsZero() {
		return fmt.Errorf("%w: no time", logstore.ErrInvalidLine)
	}
	if l.Time.Before(minTime) || l.Time.After(maxTime) {
		return fmt.Errorf("%w: time %s is outside 1900 to 2299", logstore.ErrInvalidLine, l.Time.UTC().Format(time.RFC3339))
	}
	if !l.Severity.Valid() {
		return fmt.Errorf("%w: severity %d", logstore.ErrInvalidLine, l.Severity)
	}
	return nil
}

const insertColumns = `id, time, received, source, sender, host, app, unit, container, severity, message, fields, trace_id, span_id`

func appendRow(b driver.Batch, id uint64, l logstore.LogLine) error {
	received := l.Received.UTC()
	if received.IsZero() || received.Before(minTime) || received.After(maxTime) {
		received = noReceived
	}
	fields := l.Fields
	if fields == nil {
		fields = map[string]string{}
	}
	return b.Append(id, l.Time.UTC(), received, l.Source, l.Sender, l.Host, l.App, l.Unit, l.Container,
		uint8(l.Severity), l.Message, fields, l.TraceID, l.SpanID)
}

// insertCtx lets one insert block span any number of days.
func insertCtx(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithSettings(ch.Settings{"max_partitions_per_insert_block": 0}))
}

// Append stores a batch with one insert, whichever days its lines belong to.
func (e *Engine) Append(ctx context.Context, batch []logstore.LogLine) error {
	if len(batch) == 0 {
		return nil
	}
	batch = slices.Clone(batch)
	for i := range batch {
		batch[i] = norm(batch[i])
		if err := validate(batch[i]); err != nil {
			return err
		}
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if err := e.owned(); err != nil {
		return err
	}
	b, err := e.write.PrepareBatch(insertCtx(ctx), `INSERT INTO `+e.table()+` (`+insertColumns+`)`)
	if err != nil {
		return err
	}
	// Ids follow the batch's order.
	var top uint64
	for _, l := range batch {
		top = e.nextID.Add(1)
		if err := appendRow(b, top, l); err != nil {
			_ = b.Abort()
			return err
		}
	}
	if err := b.Send(); err != nil {
		return err
	}
	e.committed.Store(top)
	return nil
}

// Days lists the days that hold lines, oldest first.
func (e *Engine) Days(ctx context.Context) ([]time.Time, error) {
	rows, err := e.read.Query(e.rctx(ctx), `SELECT DISTINCT partition FROM system.parts WHERE database = ? AND table = 'log_lines' AND active ORDER BY partition`, e.db)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		d, err := time.Parse("20060102", p)
		if err != nil {
			return nil, fmt.Errorf("log store: partition %q is not a day", p)
		}
		out = append(out, d.UTC())
	}
	return out, rows.Err()
}

// CountDay is how many lines the day holds, counted exactly.
func (e *Engine) CountDay(ctx context.Context, day time.Time) (int64, error) {
	var n uint64
	err := e.read.QueryRow(e.rctx(ctx), `SELECT count() FROM `+e.table()+` WHERE `+dayCond, dayArgs(day)...).Scan(&n)
	return int64(n), err
}

// DropDay drops the day's partition, which frees its space.
func (e *Engine) DropDay(ctx context.Context, day time.Time) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if err := e.owned(); err != nil {
		return err
	}
	return e.dropPartition(ctx, day)
}

func (e *Engine) dropPartition(ctx context.Context, day time.Time) error {
	if err := e.write.Exec(ctx, `ALTER TABLE `+e.table()+` DROP PARTITION ID '`+partitionID(day)+`'`); err != nil {
		return fmt.Errorf("dropping %s: %w", partitionID(day), err)
	}
	return nil
}

// Disk is what the table's active parts take on disk. A dropped day's parts leave the
// count at once; the server removes their files a few minutes later.
func (e *Engine) Disk(ctx context.Context) (logstore.Disk, error) {
	var used uint64
	err := e.read.QueryRow(e.rctx(ctx), `SELECT sum(bytes_on_disk) FROM system.parts WHERE database = ? AND table = 'log_lines' AND active`, e.db).Scan(&used)
	return logstore.Disk{Used: int64(used)}, err
}

// PruneSource deletes the lines of source from before cutoff, one day's partition at a
// time. A delete costs what its partition holds, not the table, and it holds no lock that
// Append waits for.
func (e *Engine) PruneSource(ctx context.Context, source string, cutoff time.Time) (int64, error) {
	if err := e.owned(); err != nil {
		return 0, err
	}
	cutoff = cutoff.UTC().Truncate(time.Microsecond)
	days, err := e.Days(ctx)
	if err != nil {
		return 0, fmt.Errorf("pruning %s: %w", source, err)
	}
	cond := `source = ? AND time < ` + micros
	var total int64
	for _, d := range days {
		if !d.Before(cutoff) {
			break
		}
		// Counted first, because a delete reports nothing.
		var n uint64
		if err := e.read.QueryRow(e.rctx(ctx), `SELECT count() FROM `+e.table()+` WHERE `+dayCond+` AND `+cond,
			append(dayArgs(d), source, cutoff.UnixMicro())...).Scan(&n); err != nil {
			return total, fmt.Errorf("pruning %s: %w", source, err)
		}
		if n == 0 {
			continue
		}
		if err := e.write.Exec(ctx, `DELETE FROM `+e.table()+` IN PARTITION ID '`+partitionID(d)+`' WHERE `+cond, source, cutoff.UnixMicro()); err != nil {
			return total, fmt.Errorf("pruning %s: %w", source, err)
		}
		total += int64(n)
	}
	return total, nil
}

// rctx adds the server-side time limit every read gets.
func (e *Engine) rctx(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithSettings(ch.Settings{"max_execution_time": readLimit}))
}

// micros is a placeholder for a time given as Unix microseconds.
const micros = `fromUnixTimestamp64Micro(toInt64(?), 'UTC')`

const dayCond = `time >= ` + micros + ` AND time < ` + micros

func dayArgs(day time.Time) []any {
	d := logstore.Day(day)
	return []any{d.UnixMicro(), d.Add(24 * time.Hour).UnixMicro()}
}

// isDeadline reports whether err is the end of ctx's deadline.
func isDeadline(ctx context.Context, err error) bool {
	return err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded))
}
