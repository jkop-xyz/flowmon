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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// Engine is the ClickHouse Log Store engine.
type Engine struct {
	// read serves queries and write serves inserts, both with a short time limit. long runs
	// what takes as long as the data does: exports, imports, drops, deletes and exact counts.
	// They are separate pools, so none can starve another of a connection.
	read, write driver.Conn
	long        *chconn.Patient
	pools       []driver.Conn // all of them, and the claim's
	// db is the database name, which chconn.Open has checked is a plain identifier.
	db string

	// own is this process's claim on the database: one Flowmon writes to it.
	own       *chconn.Owner
	closeOnce sync.Once

	// writeMu serialises appends, imports and drops, so arrival ids reach the table in order.
	writeMu sync.Mutex
	nextID  atomic.Uint64
	// committed is the highest id whose batch has been written.
	committed atomic.Uint64
	// last is the batch Append was last asked to store, for StoredDays. writeMu guards it.
	last lastBatch
	// unsettled is the last import or drop of a day when it got no answer (settle), and
	// imports numbers the staging tables. writeMu guards both.
	unsettled *unsettledSwap
	imports   int
}

// unsettledSwap is a swap that got no answer: its statement, and the staging table it reads.
type unsettledSwap struct{ stmt, staging string }

// lastBatch is a batch with an ID, the first arrival id of its first try, and how many tries
// it had. Every id from first on belongs to one of its tries.
type lastBatch struct {
	id    string
	first uint64
	tries int
	// mixed is set once an import took ids after first.
	mixed bool
}

var (
	_ logstore.Engine      = (*Engine)(nil)
	_ logstore.LineDeleter = (*Engine)(nil)
	_ logstore.Settler     = (*Engine)(nil)
)

// ErrInUse means another Flowmon holds the database. One Flowmon writes to a Log Store
// database: arrival ids come from a counter in the process, and retention drops days.
var ErrInUse = errors.New("logstore: another Flowmon is using this ClickHouse database")

// ErrLostOwnership means another Flowmon took the database over while this one was too
// slow to keep its claim, so this engine stopped writing.
var ErrLostOwnership = errors.New("logstore: another Flowmon took over this ClickHouse database")

// readLimit is the server-side time limit of a read, in seconds. It backstops calls that
// have no deadline of their own. A variable so tests can shorten it.
var readLimit = 300

// Open connects with v (settings that storeengine's ClickHouse Engine().Resolve accepted),
// creates the database if it is missing, claims it, and applies pending migrations. It
// waits up to twice ownerStale for another Flowmon's claim to die, so a restart after a
// crash gets in, and fails with ErrInUse if one is still alive. It closes its connections
// when it fails.
func Open(ctx context.Context, v storeengine.Values) (*Engine, error) {
	// One long statement, such as a day's export, runs at a time, and a few beside it.
	long, err := chconn.OpenLong(v, 4)
	if err != nil {
		return nil, fmt.Errorf("opening log store: %w", err)
	}
	pools, err := chconn.OpenPools(v, 4, 4, 2)
	if err != nil {
		long.Close()
		return nil, fmt.Errorf("opening log store: %w", err)
	}
	e := &Engine{read: pools[0], write: pools[1], pools: append(pools, long), db: v[chconn.Database]}
	e.own = chconn.NewOwner(pools[2], e.db, "logstore_owner", "log store", ErrInUse, ErrLostOwnership)
	e.long = chconn.NewPatient(long, e.own)
	if err := e.init(ctx, v[chconn.User]); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

func (e *Engine) init(ctx context.Context, user string) error {
	if err := chconn.CheckRights(ctx, e.read, user, "log store"); err != nil {
		return err
	}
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
	if err := e.own.Claim(ctx); err != nil {
		return err
	}
	if err := e.migrate(ctx); err != nil {
		return err
	}
	if err := e.dropStaging(ctx); err != nil {
		return err
	}
	// Such a swap may bring lines with newer ids.
	if err := chconn.EndStatements(ctx, e.read, e.db, "log store"); err != nil {
		return err
	}
	var top uint64
	if err := e.long.QueryRow(ctx, chconn.Count, `SELECT max(id) FROM `+e.table()).Scan(&top); err != nil {
		return fmt.Errorf("log store: reading the newest id: %w", err)
	}
	e.nextID.Store(top)
	e.committed.Store(top)
	return nil
}

// dropStaging removes the staging tables of imports that an earlier run left behind. Only the
// owner of the database runs it. It doesn't wait for a swap that still reads one: EndStatements does.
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
		err := e.long.DropStaging(ctx, "`"+e.db+"`.`"+n+"`", false)
		if err != nil && !errors.Is(err, chconn.ErrTooLong) { // the next start tries again
			return err
		}
	}
	return nil
}

// owned fails when another Flowmon has taken the database over.
func (e *Engine) owned() error { return e.own.Err() }

// Unavailable is set once another Flowmon has taken the database over, which only a restart
// or a move to another engine ends: the write queue then refuses lines.
func (e *Engine) Unavailable() error {
	if err := e.owned(); err != nil {
		return fmt.Errorf("%w: %w", logstore.ErrUnavailable, err)
	}
	return nil
}

// Name is "clickhouse".
func (e *Engine) Name() string { return "clickhouse" }

// Close releases the claim and closes the connections.
func (e *Engine) Close() error {
	e.own.Release()
	e.closeOnce.Do(func() {
		for _, p := range e.pools {
			p.Close()
		}
	})
	return nil
}

func (e *Engine) table() string        { return "`" + e.db + "`.log_lines" }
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
	// The table remembers the deduplication tokens of its last inserts, so a batch sent
	// again after a lost answer is stored once (Append). An insert counts once per day it
	// has lines of.
	func(e *Engine) []string {
		return []string{`ALTER TABLE ` + e.table() + ` MODIFY SETTING non_replicated_deduplication_window = 1000`}
	},
}

func (e *Engine) migrate(ctx context.Context) error {
	all := make([][]string, len(migrations))
	for i, m := range migrations {
		all[i] = m(e)
	}
	return chconn.Migrate(ctx, e.long, e.migrations(), "log store", all)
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

// insertLimit is how long one insert may take. Without it, sending to a server that went
// dark would block until the operating system gives the connection up.
const insertLimit = time.Minute

// insertCtx lets one insert block span any number of days. The server stores an insert
// with a token once, however often it is sent. Without one it must not compare the insert
// with earlier ones at all.
func insertCtx(ctx context.Context, token string) context.Context {
	s := ch.Settings{"max_partitions_per_insert_block": 0}
	if token != "" {
		// A user's profile can have deduplication off.
		s["insert_deduplicate"], s["insert_deduplication_token"] = 1, token
	} else {
		s["insert_deduplicate"] = 0
	}
	return ch.Context(ctx, ch.WithSettings(s))
}

// appendErr says what a failed insert means. sent says the lines were already on their way:
// the server may then have stored some of their days, whatever it answers.
func appendErr(err error, sent bool) error {
	var bad *proto.BlockError
	if errors.As(err, &bad) || errors.Is(err, ch.ErrBatchInvalid) {
		return fmt.Errorf("%w: %w", logstore.ErrInvalidLine, err) // the client can't encode a row
	}
	if sent {
		err = fmt.Errorf("%w: %w", logstore.ErrMaybeStored, err)
	}
	var answer *ch.Exception
	if !errors.As(err, &answer) {
		err = fmt.Errorf("%w: %w", logstore.ErrNoAnswer, err)
	}
	return err
}

// Append stores a batch with one insert, whichever days its lines belong to. The batch ID
// is the insert's deduplication token. A batch that is sent again gets new arrival ids,
// which count only for the days the server didn't have yet.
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
	if err := e.settle(ctx); err != nil {
		return appendErr(err, false)
	}
	ictx, cancel := context.WithTimeout(ctx, insertLimit)
	defer cancel()
	id := logstore.BatchID(ctx)
	if id == "" || id != e.last.id {
		e.last = lastBatch{id: id, first: e.nextID.Load() + 1}
	}
	ictx = insertCtx(ictx, id)
	if id != "" {
		e.last.tries++
		ictx = ch.Context(ictx, ch.WithQueryID(queryID(id, e.last.tries)))
	}
	b, err := e.write.PrepareBatch(ictx, `INSERT INTO `+e.table()+` (`+insertColumns+`)`)
	if err != nil {
		return appendErr(err, false)
	}
	// Ids follow the batch's order.
	var top uint64
	for _, l := range batch {
		top = e.nextID.Add(1)
		if err := appendRow(b, top, l); err != nil {
			_ = b.Abort()
			return appendErr(err, false)
		}
	}
	if err := b.Send(); err != nil {
		return appendErr(err, true)
	}
	e.committed.Store(top)
	return nil
}

func queryID(batchID string, try int) string { return fmt.Sprintf("flowmon-logs-%s-%d", batchID, try) }

// StoredDays is which days of the batch Append was last asked to store are stored: they have
// lines with the arrival ids of its tries. It fails while the server still runs one of them,
// which can go on after its connection broke.
func (e *Engine) StoredDays(ctx context.Context, batchID string) ([]time.Time, error) {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if err := e.owned(); err != nil {
		return nil, err
	}
	if batchID == "" || batchID != e.last.id || e.last.mixed {
		return nil, fmt.Errorf("log store: what is stored of batch %q isn't known", batchID)
	}
	var running uint64
	if err := e.write.QueryRow(e.rctx(ctx), `SELECT count() FROM system.processes WHERE startsWith(query_id, ?)`, "flowmon-logs-"+batchID+"-").Scan(&running); err != nil {
		return nil, fmt.Errorf("log store: %w", err)
	}
	if running > 0 {
		return nil, errors.New("log store: the server still works on the batch")
	}
	rows, err := e.write.Query(e.rctx(ctx), `SELECT DISTINCT toStartOfDay(time) FROM `+e.table()+` WHERE id >= ?`, e.last.first)
	if err != nil {
		return nil, fmt.Errorf("log store: %w", err)
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var d time.Time
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d.UTC())
	}
	return out, rows.Err()
}

// Days lists the days that hold lines, oldest first. A dropped day leaves empty active parts
// that the server removes later.
func (e *Engine) Days(ctx context.Context) ([]time.Time, error) {
	rows, err := e.read.Query(e.rctx(ctx), `SELECT DISTINCT partition FROM system.parts WHERE database = ? AND table = 'log_lines' AND active AND rows > 0 ORDER BY partition`, e.db)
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
	err := e.long.QueryRow(ctx, chconn.Count, `SELECT count() FROM `+e.table()+` WHERE `+dayCond, dayArgs(day)...).Scan(&n)
	return int64(n), err
}

// DaySources is what the day holds of each Data Source.
func (e *Engine) DaySources(ctx context.Context, day time.Time) (map[string]logstore.SourceUse, error) {
	rows, err := e.read.Query(e.rctx(ctx), `SELECT source, toInt64(count()), toInt64(sum(length(message) + arraySum(k -> length(k), mapKeys(fields)) + arraySum(v -> length(v), mapValues(fields)))) FROM `+e.table()+` WHERE `+dayCond+` GROUP BY source`, dayArgs(day)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]logstore.SourceUse{}
	for rows.Next() {
		var source string
		var u logstore.SourceUse
		if err := rows.Scan(&source, &u.Lines, &u.Bytes); err != nil {
			return nil, err
		}
		out[source] = u
	}
	return out, rows.Err()
}

// DropDay drops the day's partition, which frees its space.
func (e *Engine) DropDay(ctx context.Context, day time.Time) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if err := e.owned(); err != nil {
		return err
	}
	if err := e.settle(ctx); err != nil {
		return err
	}
	return e.dropPartition(ctx, day)
}

func (e *Engine) dropPartition(ctx context.Context, day time.Time) error {
	if err := e.swap(ctx, `DROP PARTITION ID '`+partitionID(day)+`'`, ""); err != nil {
		return fmt.Errorf("dropping %s: %w", partitionID(day), err)
	}
	return nil
}

// swap replaces or drops the partition of a day. writeMu is held.
func (e *Engine) swap(ctx context.Context, change, staging string) error {
	// What led here may have taken hours, in which another Flowmon can have taken over.
	if err := e.owned(); err != nil {
		return err
	}
	stmt := `ALTER TABLE ` + e.table() + ` ` + change + chconn.AnySize
	err := e.long.Exec(ctx, chconn.Swap, stmt)
	if err != nil && !chconn.Answered(err) {
		e.unsettled = &unsettledSwap{stmt, staging}
	}
	return err
}

// errSwapping means the server is still working on a swap that was given up on.
var errSwapping = errors.New("log store: the ClickHouse server is still replacing a day")

// settle fails while the server may still carry out a swap that got no answer, which would
// remove what is written to its day meanwhile. writeMu is held.
func (e *Engine) settle(ctx context.Context) error {
	if e.unsettled == nil {
		return nil
	}
	if e.unsettled.staging != "" {
		// Without its staging table, a swap that hasn't reached the server yet fails there. One
		// that is running keeps the lines it reads.
		if err := e.long.DropStaging(ctx, e.unsettled.staging, false); err != nil {
			return err
		}
	}
	running, err := chconn.SwapRunning(e.rctx(ctx), e.read, e.unsettled.stmt)
	if err != nil {
		return err
	}
	if running {
		return errSwapping
	}
	e.unsettled = nil
	return nil
}

// Disk is what the table's active parts take on disk. A dropped day's parts leave the
// count at once; the server removes their files a few minutes later.
func (e *Engine) Disk(ctx context.Context) (logstore.Disk, error) {
	var used uint64
	err := e.read.QueryRow(e.rctx(ctx), `SELECT sum(bytes_on_disk) FROM system.parts WHERE database = ? AND table = 'log_lines' AND active`, e.db).Scan(&used)
	return logstore.Disk{Used: int64(used)}, err
}

// DeleteLines deletes the lines f matches, one day's partition at a time. A delete reads and
// rewrites the parts of its partition alone: the server passes over the others by their
// _partition_id (24.8 doesn't know DELETE ... IN PARTITION). It holds no lock that Append
// waits for. The server can keep a delete waiting, without an error, while its disk has less
// free than the partition's largest part. DeleteLines gives up on it after chconn.Prune and
// leaves it to the server, and until it is done it asks for no other delete of that day,
// which would only wait behind it.
func (e *Engine) DeleteLines(ctx context.Context, f logstore.Filter) (int64, error) {
	if err := f.ValidateDelete(); err != nil {
		return 0, err
	}
	if err := e.owned(); err != nil {
		return 0, err
	}
	what := "deleting lines of " + strings.Join(f.Sources, ", ")
	days, err := e.daysIn(ctx, f)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	queued, err := e.unfinished(ctx)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	var total int64
	var waiting []string
	for _, d := range slices.Backward(days) {
		cond, args := where(inDay(f, d))
		// Counted first, because a delete reports nothing.
		var n uint64
		if err := e.long.QueryRow(ctx, chconn.Prune, `SELECT count() FROM `+e.table()+` WHERE `+cond, args...).Scan(&n); err != nil {
			return total, fmt.Errorf("%s: %w", what, err)
		}
		if n == 0 {
			continue
		}
		if slices.ContainsFunc(queued, func(command string) bool { return strings.Contains(command, "'"+partitionID(d)+"'") }) {
			waiting = append(waiting, d.Format("2006-01-02"))
			continue
		}
		if err := e.long.Exec(ctx, chconn.Prune, `DELETE FROM `+e.table()+` WHERE _partition_id = '`+partitionID(d)+`' AND `+cond, args...); err != nil {
			return total, fmt.Errorf("%s: %w", what, err)
		}
		total += int64(n)
	}
	if len(waiting) > 0 {
		return total, fmt.Errorf("%w: %s on %s", logstore.ErrDeleteQueued, what, strings.Join(waiting, ", "))
	}
	return total, nil
}

// unfinished lists the deletes of lines the server hasn't finished, as it writes them. Each
// has the partition's id in quotes, also one of an earlier Flowmon (IN PARTITION ID '...').
func (e *Engine) unfinished(ctx context.Context) ([]string, error) {
	rows, err := e.read.Query(e.rctx(ctx), `SELECT command FROM system.mutations WHERE database = ? AND table = 'log_lines' AND NOT is_done`, e.db)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// rctx adds the server-side time limit every read gets.
func (e *Engine) rctx(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithSettings(ch.Settings{"max_execution_time": readLimit}))
}

// exportCtx is for a day's export, whose lines wait while what they feed is busy. By default
// the server ends a statement whose client takes nothing for 5 minutes (send_timeout).
func exportCtx(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithSettings(ch.Settings{"send_timeout": int(chconn.Limits[chconn.Export].Seconds())}))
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
