// Package clickhouse is the Log Store engine on an external ClickHouse server (ADR 0010):
// one MergeTree table partitioned by UTC day, so retention drops whole partitions, and
// numbered migrations that refuse a newer schema, like the DuckDB engine.
//
// One Flowmon writes to a database. Arrival ids come from a counter this process keeps,
// so two Flowmons sharing a database would hand out the same ids.
package clickhouse

import (
	"context"
	"errors"
	"fmt"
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
	conn driver.Conn
	// db is the database name, which chconn.Open has checked is a plain identifier.
	db string

	// writeMu serialises writes, imports and drops, so arrival ids reach the table in order.
	writeMu sync.Mutex
	nextID  atomic.Uint64
	// committed is the highest id whose batch has been written.
	committed atomic.Uint64
}

var (
	_ logstore.Engine       = (*Engine)(nil)
	_ logstore.SourcePruner = (*Engine)(nil)
)

// Open connects with v (settings that storeengine's ClickHouse Engine().Resolve accepted),
// creates the database if it is missing, and applies pending migrations. It closes the
// connection when it fails.
func Open(ctx context.Context, v storeengine.Values) (*Engine, error) {
	conn, err := chconn.Open(v)
	if err != nil {
		return nil, fmt.Errorf("opening log store: %w", err)
	}
	e := &Engine{conn: conn, db: v[chconn.Database]}
	if err := e.init(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return e, nil
}

func (e *Engine) init(ctx context.Context) error {
	// CREATE DATABASE needs a right a user who works only inside it may lack, so look first.
	var exists uint64
	if err := e.conn.QueryRow(ctx, `SELECT count() FROM system.databases WHERE name = ?`, e.db).Scan(&exists); err != nil {
		return fmt.Errorf("log store: %w", err)
	}
	if exists == 0 {
		if err := e.conn.Exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+e.db+"`"); err != nil {
			return fmt.Errorf("log store: creating database %s: %w", e.db, err)
		}
	}
	if err := e.migrate(ctx); err != nil {
		return err
	}
	var top uint64
	if err := e.conn.QueryRow(ctx, `SELECT max(id) FROM `+e.table()).Scan(&top); err != nil {
		return fmt.Errorf("log store: reading the newest id: %w", err)
	}
	e.nextID.Store(top)
	e.committed.Store(top)
	return nil
}

// Name is "clickhouse".
func (e *Engine) Name() string { return "clickhouse" }

// Close closes the connection.
func (e *Engine) Close() error { return e.conn.Close() }

func (e *Engine) table() string        { return "`" + e.db + "`.log_lines" }
func (e *Engine) importTable() string  { return "`" + e.db + "`.log_lines_import" }
func (e *Engine) migrations() string   { return "`" + e.db + "`.logstore_migrations" }
func partitionID(day time.Time) string { return logstore.Day(day).Format("20060102") }

// logLinesDDL is migration 1. The table is partitioned by UTC day. It is ordered by time,
// then arrival id: the Logs page asks for the newest lines first, and a time-ordered table
// answers that by reading the newest rows and stopping, where a table ordered by Data
// Source and host sorts every match. Filters on source, host and the other columns scan
// low-cardinality columns, which is cheap (ADR 0010 has the measurements). The skip
// indexes are: id, so Tail skips what it has seen; trigrams of the lowercased message, so
// a rare Text search skips most granules; and blooms for trace and span ids.
const logLinesDDL = `CREATE TABLE %s (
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
// applied migration; add a new one. Each entry is run with the table names filled in by
// its function.
var migrations = []func(e *Engine) []string{
	func(e *Engine) []string {
		return []string{fmt.Sprintf(logLinesDDL, e.table())}
	},
}

func (e *Engine) migrate(ctx context.Context) error {
	if err := e.conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+e.migrations()+
		` (version UInt32, applied_at DateTime64(6, 'UTC')) ENGINE = MergeTree ORDER BY version`); err != nil {
		return fmt.Errorf("log store migrations: %w", err)
	}
	var current uint32
	if err := e.conn.QueryRow(ctx, `SELECT max(version) FROM `+e.migrations()).Scan(&current); err != nil {
		return fmt.Errorf("log store migrations: %w", err)
	}
	if int(current) > len(migrations) {
		return fmt.Errorf("log store is at schema version %d, newer than this Flowmon (%d); upgrade Flowmon", current, len(migrations))
	}
	for v := int(current) + 1; v <= len(migrations); v++ {
		for _, stmt := range migrations[v-1](e) {
			if err := e.conn.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("log store migration %d: %w", v, err)
			}
		}
		if err := e.conn.Exec(ctx, `INSERT INTO `+e.migrations()+` (version, applied_at) VALUES (?, now64(6, 'UTC'))`, uint32(v)); err != nil {
			return fmt.Errorf("log store migration %d: %w", v, err)
		}
	}
	return nil
}

// SchemaVersion returns the applied schema version.
func (e *Engine) SchemaVersion(ctx context.Context) (int, error) {
	var v uint32
	err := e.conn.QueryRow(ctx, `SELECT max(version) FROM `+e.migrations()).Scan(&v)
	return int(v), err
}

// ClickHouse's DateTime64 holds 1900-01-01 to 2299-12-31.
var (
	minTime = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2299, 12, 31, 23, 59, 59, 999999000, time.UTC)
	// noReceived stands for a zero Received, which DateTime64 can't hold.
	noReceived = minTime
)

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
	for _, l := range batch {
		if err := validate(l); err != nil {
			return err
		}
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	b, err := e.conn.PrepareBatch(insertCtx(ctx), `INSERT INTO `+e.table()+` (`+insertColumns+`)`)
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
	rows, err := e.conn.Query(ctx, `SELECT DISTINCT partition FROM system.parts WHERE database = ? AND table = 'log_lines' AND active ORDER BY partition`, e.db)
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
	err := e.conn.QueryRow(ctx, `SELECT count() FROM `+e.table()+` WHERE `+dayCond, dayArgs(day)...).Scan(&n)
	return int64(n), err
}

// DropDay drops the day's partition, which frees its space.
func (e *Engine) DropDay(ctx context.Context, day time.Time) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	return e.dropPartition(ctx, day)
}

func (e *Engine) dropPartition(ctx context.Context, day time.Time) error {
	if err := e.conn.Exec(ctx, `ALTER TABLE `+e.table()+` DROP PARTITION ID '`+partitionID(day)+`'`); err != nil {
		return fmt.Errorf("dropping %s: %w", partitionID(day), err)
	}
	return nil
}

// Disk is what the table's active parts take on disk. A dropped day's parts leave the
// count at once; the server removes their files a few minutes later.
func (e *Engine) Disk(ctx context.Context) (logstore.Disk, error) {
	var used uint64
	err := e.conn.QueryRow(ctx, `SELECT sum(bytes_on_disk) FROM system.parts WHERE database = ? AND table = 'log_lines' AND active`, e.db).Scan(&used)
	return logstore.Disk{Used: int64(used)}, err
}

// PruneSource deletes the lines of source from before cutoff.
func (e *Engine) PruneSource(ctx context.Context, source string, cutoff time.Time) (int64, error) {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	cond, args := `source = ? AND time < `+micros, []any{source, cutoff.UTC().UnixMicro()}
	var n uint64
	if err := e.conn.QueryRow(ctx, `SELECT count() FROM `+e.table()+` WHERE `+cond, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("pruning %s: %w", source, err)
	}
	if n == 0 {
		return 0, nil
	}
	if err := e.conn.Exec(ctx, `DELETE FROM `+e.table()+` WHERE `+cond, args...); err != nil {
		return 0, fmt.Errorf("pruning %s: %w", source, err)
	}
	return int64(n), nil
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
