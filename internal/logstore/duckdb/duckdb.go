// Package duckdb is the Log Store engine on embedded DuckDB: its own file, one table per
// UTC day so retention drops whole days, and numbered migrations that refuse a newer
// schema, like the Flow Store.
package duckdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	duck "github.com/duckdb/duckdb-go/v2"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// Options configure the engine.
type Options struct {
	// MemoryLimit is DuckDB's memory_limit, e.g. "512MB". Empty uses DuckDB's default.
	MemoryLimit string
	// Threads is DuckDB's thread count. 0 uses DuckDB's default.
	Threads int
	// Logger gets the Debug records of migrations; nil logs nothing.
	Logger *slog.Logger
}

// Engine is the DuckDB Log Store engine.
type Engine struct {
	path      string
	db        *sql.DB
	connector *duck.Connector
	logger    *slog.Logger

	// writeMu serialises writes, imports and drops.
	writeMu sync.Mutex

	mu sync.Mutex
	// days are the day tables that exist, by day.
	days map[time.Time]string
	// maxID is the newest line id in each day table, so Tail skips tables with nothing new.
	maxID map[string]uint64

	nextID atomic.Uint64
	// committed is the highest id whose batch has been written.
	committed atomic.Uint64
}

var _ logstore.Engine = (*Engine)(nil)

// Open opens (or creates) the Log Store file at path and applies pending migrations.
func Open(ctx context.Context, path string, opts Options) (*Engine, error) {
	connector, err := duck.NewConnector(path, func(execer driver.ExecerContext) error {
		var settings []string
		if opts.MemoryLimit != "" {
			settings = append(settings, fmt.Sprintf("SET memory_limit = '%s'", strings.ReplaceAll(opts.MemoryLimit, "'", "")))
		}
		if opts.Threads > 0 {
			settings = append(settings, fmt.Sprintf("SET threads = %d", opts.Threads))
		}
		settings = append(settings, "SET TimeZone = 'UTC'")
		for _, s := range settings {
			if _, err := execer.ExecContext(context.Background(), s, nil); err != nil {
				return fmt.Errorf("%s: %w", s, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("opening log store: %w", err)
	}
	e := &Engine{path: path, db: sql.OpenDB(duckfile.Settle(connector)), connector: connector, logger: opts.Logger,
		days: map[time.Time]string{}, maxID: map[string]uint64{}}
	if err := e.migrate(ctx); err != nil {
		e.Close()
		return nil, err
	}
	if err := e.load(ctx); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// Name is "duckdb".
func (e *Engine) Name() string { return "duckdb" }

// Close closes the engine.
func (e *Engine) Close() error {
	err := e.db.Close()
	if cerr := e.connector.Close(); err == nil {
		err = cerr
	}
	return err
}

type migration func(ctx context.Context, tx *sql.Tx) error

// migrations are applied in order and recorded in logstore_migrations. Never edit an
// applied migration; add a new one. A change to the day-table shape must also alter every
// existing day table.
var migrations = []migration{
	// 1: catalogue of day tables.
	func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE log_days (day DATE PRIMARY KEY, table_name VARCHAR NOT NULL UNIQUE)`)
		return err
	},
}

func (e *Engine) migrate(ctx context.Context) error {
	if _, err := e.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS logstore_migrations (version INTEGER PRIMARY KEY, applied_at TIMESTAMP NOT NULL)`); err != nil {
		return fmt.Errorf("log store migrations: %w", err)
	}
	current, err := e.SchemaVersion(ctx)
	if err != nil {
		return fmt.Errorf("log store migrations: %w", err)
	}
	if current > len(migrations) {
		return fmt.Errorf("log store is at schema version %d, newer than this Flowmon (%d); upgrade Flowmon", current, len(migrations))
	}
	if e.logger != nil {
		e.logger.Debug("checking the Log Store schema", "path", e.path, "version", current, "latest", len(migrations))
	}
	for v := current + 1; v <= len(migrations); v++ {
		if e.logger != nil {
			e.logger.Debug("applying a Log Store migration", "version", v)
		}
		tx, err := e.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := migrations[v-1](ctx, tx); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("log store migration %d: %w", v, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO logstore_migrations VALUES (?, ?)`, v, time.Now().UTC()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("log store migration %d: %w", v, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("log store migration %d: %w", v, err)
		}
	}
	return nil
}

// SchemaVersion returns the applied schema version.
func (e *Engine) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := e.db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM logstore_migrations`).Scan(&v)
	return v, err
}

// load reads the catalogue, and the newest id of each table.
func (e *Engine) load(ctx context.Context) error {
	rows, err := e.db.QueryContext(ctx, `SELECT day, table_name FROM log_days`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var d time.Time
		var name string
		if err := rows.Scan(&d, &name); err != nil {
			rows.Close()
			return err
		}
		e.days[logstore.Day(d)] = name
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	var top uint64
	for _, name := range e.days {
		var m uint64
		if err := e.db.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM `+name).Scan(&m); err != nil {
			return err
		}
		e.maxID[name] = m
		top = max(top, m)
	}
	e.nextID.Store(top)
	e.committed.Store(top)
	return nil
}

func tableName(day time.Time) string { return "logs_" + day.UTC().Format("20060102") }

const dayColumns = `(
	id UBIGINT NOT NULL,
	time TIMESTAMP NOT NULL,
	received TIMESTAMP NOT NULL,
	source VARCHAR NOT NULL,
	sender VARCHAR NOT NULL,
	host VARCHAR NOT NULL,
	app VARCHAR NOT NULL,
	unit VARCHAR NOT NULL,
	container VARCHAR NOT NULL,
	severity UTINYINT NOT NULL,
	message VARCHAR NOT NULL,
	fields MAP(VARCHAR, VARCHAR) NOT NULL,
	trace_id VARCHAR NOT NULL,
	span_id VARCHAR NOT NULL
)`

// ensureDay creates the day's table if it doesn't exist.
func (e *Engine) ensureDay(ctx context.Context, day time.Time) (string, error) {
	e.mu.Lock()
	name, ok := e.days[day]
	e.mu.Unlock()
	if ok {
		return name, nil
	}
	name = tableName(day)
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+name+` `+dayColumns); err != nil {
		return "", fmt.Errorf("creating %s: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO log_days VALUES (?, ?) ON CONFLICT DO NOTHING`, day, name); err != nil {
		return "", fmt.Errorf("registering %s: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	e.mu.Lock()
	e.days[day] = name
	e.mu.Unlock()
	return name, nil
}

func validate(l logstore.LogLine) error {
	if l.Time.IsZero() {
		return fmt.Errorf("%w: no time", logstore.ErrInvalidLine)
	}
	if !l.Severity.Valid() {
		return fmt.Errorf("%w: severity %d", logstore.ErrInvalidLine, l.Severity)
	}
	return nil
}

func fieldsValue(f map[string]string) duck.Map {
	m := make(duck.Map, len(f))
	for k, v := range f {
		m[k] = v
	}
	return m
}

// stored is a line with the id it is stored under.
type stored struct {
	id   uint64
	line logstore.LogLine
}

// appendRow appends one line under its id.
func appendRow(app *duck.Appender, id uint64, l logstore.LogLine) error {
	return app.AppendRow(id, l.Time.UTC(), l.Received.UTC(), l.Source, l.Sender, l.Host, l.App, l.Unit,
		l.Container, uint8(l.Severity), l.Message, fieldsValue(l.Fields), l.TraceID, l.SpanID)
}

// appendTo writes lines to table through an appender on dc.
func appendTo(dc driver.Conn, table string, lines []stored) error {
	app, err := duck.NewAppenderFromConn(dc, "", table)
	if err != nil {
		return fmt.Errorf("appender for %s: %w", table, err)
	}
	for _, l := range lines {
		if err := appendRow(app, l.id, l.line); err != nil {
			_ = app.Close()
			return fmt.Errorf("appending to %s: %w", table, err)
		}
	}
	if err := app.Close(); err != nil {
		return fmt.Errorf("flushing %s: %w", table, err)
	}
	return nil
}

// Append stores a batch, on all of its days or on none.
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
	// Ids follow the batch's order, whichever days the lines go to.
	byDay := map[time.Time][]stored{}
	var top uint64
	for _, l := range batch {
		d := logstore.Day(l.Time)
		top = e.nextID.Add(1)
		byDay[d] = append(byDay[d], stored{top, l})
	}
	tables := map[string][]stored{}
	for d, lines := range byDay {
		name, err := e.ensureDay(ctx, d)
		if err != nil {
			return err
		}
		tables[name] = lines
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// One transaction, so that a batch that fails is stored on none of its days and can be
	// appended again. ctx interrupts neither end of it: a BEGIN that DuckDB carried out and
	// reported as cancelled would leave the connection in a transaction in the pool, and such
	// a COMMIT would have the batch stored twice.
	done := context.WithoutCancel(ctx)
	if _, err := conn.ExecContext(done, "BEGIN TRANSACTION"); err != nil {
		return err
	}
	err = conn.Raw(func(dc any) error {
		for name, lines := range tables {
			if err := appendTo(duckfile.Native(dc), name, lines); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		_, err = conn.ExecContext(done, "COMMIT")
	}
	if err != nil {
		_, _ = conn.ExecContext(done, "ROLLBACK")
		return err
	}
	e.mu.Lock()
	for name, lines := range tables {
		e.maxID[name] = max(e.maxID[name], lines[len(lines)-1].id)
	}
	e.mu.Unlock()
	e.committed.Store(top)
	return nil
}

// Disk measures the space the Log Store takes.
func (e *Engine) Disk(ctx context.Context) (logstore.Disk, error) {
	var blockSize, usedBlocks int64
	err := e.db.QueryRowContext(ctx, `SELECT block_size, used_blocks FROM pragma_database_size() WHERE database_name = current_database()`).
		Scan(&blockSize, &usedBlocks)
	if err != nil {
		return logstore.Disk{}, err
	}
	d := logstore.Disk{Used: blockSize * usedBlocks}
	if fi, err := os.Stat(e.path); err == nil {
		d.File += fi.Size()
	}
	if fi, err := os.Stat(e.path + ".wal"); err == nil {
		d.File += fi.Size()
		d.Used += fi.Size()
	}
	return d, nil
}

// Days lists the days that hold lines.
func (e *Engine) Days(context.Context) ([]time.Time, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]time.Time, 0, len(e.days))
	for d := range e.days {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return out, nil
}

func (e *Engine) table(day time.Time) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	name, ok := e.days[logstore.Day(day)]
	return name, ok
}

// CountDay is how many lines the day holds.
func (e *Engine) CountDay(ctx context.Context, day time.Time) (int64, error) {
	name, ok := e.table(day)
	if !ok {
		return 0, nil
	}
	var n int64
	err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM `+name).Scan(&n)
	return n, err
}

// DropDay removes the day and frees its blocks.
func (e *Engine) DropDay(ctx context.Context, day time.Time) error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	return e.dropDay(ctx, day)
}

var _ logstore.SourcePruner = (*Engine)(nil)

// PruneSource deletes the lines of source from before cutoff.
func (e *Engine) PruneSource(ctx context.Context, source string, cutoff time.Time) (int64, error) {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	cutoff = cutoff.UTC()
	e.mu.Lock()
	var names []string
	for day, name := range e.days {
		if !day.After(cutoff) {
			names = append(names, name)
		}
	}
	e.mu.Unlock()
	var total int64
	for _, name := range names {
		res, err := e.db.ExecContext(ctx, `DELETE FROM `+name+` WHERE source = ? AND time < ?`, source, cutoff)
		if err != nil {
			return total, fmt.Errorf("pruning %s: %w", name, err)
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// dropDay is DropDay with writeMu held.
func (e *Engine) dropDay(ctx context.Context, day time.Time) error {
	day = logstore.Day(day)
	name, ok := e.table(day)
	if !ok {
		return nil
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+name); err != nil {
		return fmt.Errorf("dropping %s: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM log_days WHERE table_name = ?`, name); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.days, day)
	delete(e.maxID, name)
	e.mu.Unlock()
	// Dropped blocks are reused only after a checkpoint.
	if _, err := e.db.ExecContext(ctx, `CHECKPOINT`); err != nil {
		return fmt.Errorf("checkpoint after dropping %s: %w", name, err)
	}
	return nil
}
