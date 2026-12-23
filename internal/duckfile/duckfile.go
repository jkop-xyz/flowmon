// Package duckfile is the embedded DuckDB file that holds the Flow Store: its settings
// and state (internal/flowstore) and, with the DuckDB Flow Data engine
// (internal/flowdata/duckdb), the bulk Flow Data. It owns the one database handle both
// share, the file-level operations (size, memory, checkpoint, snapshot) and the
// migration runner each of them uses for its own schema track.
package duckfile

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"
	"golang.org/x/sync/semaphore"
)

// Options configure the file's DuckDB instance.
type Options struct {
	// MemoryLimit is DuckDB's memory_limit, e.g. "1GB". Empty uses DuckDB's default.
	MemoryLimit string
	// Threads is DuckDB's thread count. 0 uses DuckDB's default.
	Threads int
	// Logger gets the Debug records of migrations; nil logs nothing.
	Logger *slog.Logger
}

// legacyTable is the migration table of the Flow Store before it was split: one linear
// track of 29 migrations for state and Flow Data together. It is now the state track.
const legacyTable = "flowmon_migrations"

// File is an open DuckDB file. It is safe for concurrent use.
type File struct {
	path      string
	db        *sql.DB
	connector *duckdb.Connector
	logger    *slog.Logger
	// legacy is the version of the single pre-split migration track when the file was
	// opened (0 for a new file). Flow Data starts its own track from it.
	legacy int

	snapshotMu sync.Mutex

	// writeMu is the file's write lock, shared by Flow Data and the state: writes that
	// read before they write, rewrites and drops of tables, and the checkpoint all take
	// it, because DuckDB's CHECKPOINT fails while another transaction is writing.
	// It is first come, first served, so a job that takes it again and again lets a waiting
	// write in between.
	writeMu *semaphore.Weighted
}

// Open opens (or creates) the file at path.
func Open(ctx context.Context, path string, opts Options) (*File, error) {
	removeStaleSnapshots(path)
	connector, err := duckdb.NewConnector(path, func(execer driver.ExecerContext) error {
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
		return nil, fmt.Errorf("opening flow store: %w", err)
	}
	f := &File{path: path, db: sql.OpenDB(Settle(connector)), connector: connector, logger: opts.Logger, writeMu: semaphore.NewWeighted(1)}
	if _, err := f.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+legacyTable+` (version INTEGER PRIMARY KEY, applied_at TIMESTAMP NOT NULL)`); err != nil {
		f.Close()
		return nil, fmt.Errorf("flow store migrations: %w", err)
	}
	if err := f.db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM `+legacyTable).Scan(&f.legacy); err != nil {
		f.Close()
		return nil, fmt.Errorf("flow store migrations: %w", err)
	}
	return f, nil
}

// Close closes the file.
func (f *File) Close() error {
	err := f.db.Close()
	if cerr := f.connector.Close(); err == nil {
		err = cerr
	}
	return err
}

// DB is the shared database handle.
func (f *File) DB() *sql.DB { return f.db }

// Connector is the DuckDB connector behind DB, for appenders.
func (f *File) Connector() *duckdb.Connector { return f.connector }

// Path is the file's path.
func (f *File) Path() string { return f.path }

// LegacyVersion is the version the pre-split migration track had reached when the file
// was opened, 0 for a new file.
func (f *File) LegacyVersion() int { return f.legacy }

// Lock takes the file's write lock. Flow Data and the state both take it around writes
// that must not overlap each other or a checkpoint. It is not reentrant.
func (f *File) Lock() { _ = f.writeMu.Acquire(context.Background(), 1) }

// LockContext is Lock, giving up when ctx ends first.
func (f *File) LockContext(ctx context.Context) error { return f.writeMu.Acquire(ctx, 1) }

// Unlock releases the lock Lock took.
func (f *File) Unlock() { f.writeMu.Release(1) }

// Has reports whether the file has a table called name.
func (f *File) Has(ctx context.Context, name string) (bool, error) {
	var n int
	err := f.db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name = ?`, name).Scan(&n)
	return n > 0, err
}

// Migration is one schema change, applied in a transaction.
type Migration func(ctx context.Context, tx *sql.Tx) error

// Stmt is a Migration of one statement.
func Stmt(q string) Migration {
	return func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, q)
		return err
	}
}

// Strings runs a query that returns one string column.
func Strings(ctx context.Context, tx *sql.Tx, q string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Migrate applies the migrations of one track that haven't been applied, recording each
// in table. Never edit an applied migration; add a new one.
//
// A track that has no table yet starts at baseline: the migrations up to it count as
// applied without running. The state track's table is the pre-split one and already
// holds its versions, so its baseline is unused. Flow Data's baseline is the version the
// pre-split track had reached, so a file from before the split needs no migration.
func (f *File) Migrate(ctx context.Context, name, table string, baseline int, ms []Migration) error {
	db := f.db
	// The table and its baseline rows are created together, so a crash can't leave a
	// track that has a table but not the versions it started from.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s migrations: %w", name, err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name = ?`, table).Scan(&exists); err != nil {
		return fmt.Errorf("%s migrations: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+table+` (version INTEGER PRIMARY KEY, applied_at TIMESTAMP NOT NULL)`); err != nil {
		return fmt.Errorf("%s migrations: %w", name, err)
	}
	if exists == 0 && baseline > 0 {
		if baseline > len(ms) {
			baseline = len(ms)
		}
		for v := 1; v <= baseline; v++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` VALUES (?, ?)`, v, time.Now().UTC()); err != nil {
				return fmt.Errorf("%s migrations: %w", name, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s migrations: %w", name, err)
	}
	var current int
	if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM `+table).Scan(&current); err != nil {
		return fmt.Errorf("%s migrations: %w", name, err)
	}
	if current > len(ms) {
		return fmt.Errorf("%s is at schema version %d, newer than this Flowmon (%d); upgrade Flowmon", name, current, len(ms))
	}
	if f.logger != nil {
		f.logger.Debug("checking a Flow Store schema", "track", name, "path", f.path, "version", current, "latest", len(ms))
	}
	for v := current + 1; v <= len(ms); v++ {
		if f.logger != nil {
			f.logger.Debug("applying a Flow Store migration", "track", name, "version", v)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := ms[v-1](ctx, tx); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("%s migration %d: %w", name, v, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` VALUES (?, ?)`, v, time.Now().UTC()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("%s migration %d: %w", name, v, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("%s migration %d: %w", name, v, err)
		}
	}
	return nil
}

// Version returns the version a migration table has reached.
func (f *File) Version(ctx context.Context, table string) (int, error) {
	var v int
	err := f.db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM `+table).Scan(&v)
	return v, err
}

// Disk is the space the file takes.
type Disk struct {
	// Used is what the data takes: the database's used blocks plus its write-ahead log.
	// Dropped tables free their blocks at the next checkpoint for reuse, but the file
	// doesn't shrink, so File can be larger than Used.
	Used int64
	// File is the size of the database and write-ahead log files.
	File int64
}

// Disk measures the space the file takes.
func (f *File) Disk(ctx context.Context) (Disk, error) {
	var blockSize, usedBlocks int64
	err := f.db.QueryRowContext(ctx, `SELECT block_size, used_blocks FROM pragma_database_size() WHERE database_name = current_database()`).
		Scan(&blockSize, &usedBlocks)
	if err != nil {
		return Disk{}, err
	}
	d := Disk{Used: blockSize * usedBlocks}
	if fi, err := os.Stat(f.path); err == nil {
		d.File += fi.Size()
	}
	if fi, err := os.Stat(f.path + ".wal"); err == nil {
		d.File += fi.Size()
		d.Used += fi.Size()
	}
	return d, nil
}

// Memory is DuckDB's memory use and settings.
type Memory struct {
	Used int64
	// Limit is DuckDB's memory_limit as it reports it, such as "953.6 MiB".
	Limit   string
	Threads int
}

// Memory reports DuckDB's memory use, memory limit and thread count.
func (f *File) Memory(ctx context.Context) (Memory, error) {
	var m Memory
	err := f.db.QueryRowContext(ctx, `SELECT (SELECT coalesce(sum(memory_usage_bytes), 0) FROM duckdb_memory()),
		current_setting('memory_limit'), current_setting('threads')`).Scan(&m.Used, &m.Limit, &m.Threads)
	return m, err
}

// Checkpoint writes the write-ahead log into the database, which also frees the blocks
// of dropped tables. It takes the write lock.
func (f *File) Checkpoint(ctx context.Context) error {
	f.Lock()
	defer f.Unlock()
	_, err := f.db.ExecContext(ctx, `CHECKPOINT`)
	return err
}

// ErrSnapshotRunning means another snapshot is being taken.
var ErrSnapshotRunning = errors.New("a snapshot is already being taken")

// Snapshot is a consistent copy of the file: a DuckDB file that replaces flows.duckdb to
// restore. Close removes it.
type Snapshot struct {
	*os.File
	Size int64
	dir  string
}

// Close closes and removes the snapshot.
func (sn *Snapshot) Close() error {
	err := sn.File.Close()
	if rerr := os.RemoveAll(sn.dir); err == nil {
		err = rerr
	}
	return err
}

// snapshotPrefix names the directories snapshots are taken in, next to the file (which
// has room for one); Open removes any left by a crash.
const snapshotPrefix = ".flows-snapshot-"

// Snapshot copies the file into a new DuckDB file in a single transaction, so the copy
// holds exactly what was committed when it started. Collection continues meanwhile. One
// snapshot is taken at a time.
func (f *File) Snapshot(ctx context.Context) (*Snapshot, error) {
	if !f.snapshotMu.TryLock() {
		return nil, ErrSnapshotRunning
	}
	defer f.snapshotMu.Unlock()
	dir, err := os.MkdirTemp(filepath.Dir(f.path), snapshotPrefix)
	if err != nil {
		return nil, err
	}
	sn, err := f.snapshotInto(ctx, filepath.Join(dir, "flows.duckdb"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	sn.dir = dir
	return sn, nil
}

func (f *File) snapshotInto(ctx context.Context, path string) (*Snapshot, error) {
	conn, err := f.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var db string
	if err := conn.QueryRowContext(ctx, `SELECT current_database()`).Scan(&db); err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `ATTACH '`+strings.ReplaceAll(path, "'", "''")+`' AS flowmon_snapshot`); err != nil {
		return nil, fmt.Errorf("creating the snapshot: %w", err)
	}
	_, err = conn.ExecContext(ctx, `COPY FROM DATABASE "`+strings.ReplaceAll(db, `"`, `""`)+`" TO flowmon_snapshot`)
	// Detaching checkpoints the copy into its file; it runs even when the copy failed.
	if _, derr := conn.ExecContext(context.WithoutCancel(ctx), `DETACH flowmon_snapshot`); err == nil && derr != nil {
		err = fmt.Errorf("closing the snapshot: %w", derr)
	}
	if err != nil {
		return nil, fmt.Errorf("copying into the snapshot: %w", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	return &Snapshot{File: file, Size: fi.Size()}, nil
}

// removeStaleSnapshots removes snapshots left next to the file by a crash.
func removeStaleSnapshots(path string) {
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(path), snapshotPrefix+"*"))
	for _, m := range matches {
		os.RemoveAll(m)
	}
}
