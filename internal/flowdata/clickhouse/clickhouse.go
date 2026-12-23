// Package clickhouse is the Flow Data engine on an external ClickHouse server (ADR 0010).
// This ticket's part is the write path: batched inserts of raw Flows and their Rollups,
// Domain Rollups, Top Remote IPs, DNS Queries, Interface Counters, Device Health, SNMP
// hours and first-seen records, the day operations that retention, the disk cap and
// reprocessing use, the Sets, and every read.
//
// Every table is partitioned by UTC day. One Flowmon writes to a database: it keeps the
// Top Remote IPs build state and the ASN Owner names in memory, so a second one would
// disagree with it. The owner row (see chconn.Owner) enforces that.
package clickhouse

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"golang.org/x/sync/semaphore"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

//go:embed migration1.sql
var migration1 string

// ErrInUse means another Flowmon holds the database.
var ErrInUse = errors.New("flowdata: another Flowmon is using this ClickHouse database")

// ErrLostOwnership means another Flowmon took the database over while this one was too
// slow to keep its claim, so this engine stopped writing.
var ErrLostOwnership = errors.New("flowdata: another Flowmon took over this ClickHouse database")

// Store is the ClickHouse Flow Data engine. It is safe for concurrent use.
type Store struct {
	// read serves the pages' queries and write the inserts, both with a short time limit.
	// long runs what takes as long as the data does, such as exports, builds, merges and
	// deletes. Separate pools, so none can starve another of a connection.
	read, write driver.Conn
	long        *chconn.Patient
	pools       []driver.Conn // all of them, and the claim's
	db          string
	own         *chconn.Owner
	closeOnce   sync.Once

	// stageMu lets one ReplaceDay or build fill its staging table at a time. A store move
	// replaces every Table of a day at once.
	stageMu turn
	// stages numbers the staging tables, so that no two uses share a name.
	stages atomic.Uint64
	// rewriteMu serialises RewriteDay, and arrivals keeps what is written to a day meanwhile.
	rewriteMu turn
	arrivals  flowdata.Arrivals[dayKey]
	// domainMu keeps the Domain Rollup builder and a rebuild after reprocessing apart.
	domainMu turn
	// fillMu serialises FillDomains, whose calls share one scratch table.
	fillMu turn

	mu       sync.Mutex
	dayLocks map[dayKey]*semaphore.Weighted
	asns     map[uint32]string
	dirty    map[dirtyKey]time.Time // partitions of aggregating tables, and when each was last written, since the last Compact
	// unsettled are the days whose last swap got no answer (settle), and leftover the staging
	// tables that could not be dropped yet.
	unsettled map[dayKey]unsettledSwap
	leftover  []string

	// beforeInsert, set by tests, fails an insert into a table before it is sent.
	beforeInsert func(table string) error
	// beforeStateApply, set by tests, runs between writing Top Remote IPs state and applying it.
	beforeStateApply func()

	topBuilt map[period]bool
	topDirty map[period]bool
}

type dirtyKey struct {
	table string
	id    string
}

var _ flowdata.ReprocessStore = (*Store)(nil)

// readLimit is the server-side time limit of a read, in seconds.
const readLimit = 300

// longConns is how many statements of s.long can run at once: the exports of a whole day,
// which a store move starts together, and some counts and builds beside them.
var longConns = len(flowdata.Tables) + 8

// Open connects with v (settings that storeengine's ClickHouse Engine().Resolve accepted),
// creates the database if it is missing, claims it, and applies pending migrations. It
// closes its connections when it fails.
func Open(ctx context.Context, v storeengine.Values) (*Store, error) {
	pools, err := chconn.OpenPools(v, 4, 4, 2)
	if err != nil {
		return nil, fmt.Errorf("opening Flow Data: %w", err)
	}
	long, err := chconn.OpenLong(v, longConns)
	if err != nil {
		for _, p := range pools {
			p.Close()
		}
		return nil, fmt.Errorf("opening Flow Data: %w", err)
	}
	s := &Store{read: pools[0], write: pools[1], pools: append(pools, long), db: v[chconn.Database], asns: map[uint32]string{}, dirty: map[dirtyKey]time.Time{}, dayLocks: map[dayKey]*semaphore.Weighted{}, unsettled: map[dayKey]unsettledSwap{},
		topBuilt: map[period]bool{}, topDirty: map[period]bool{},
		stageMu: newTurn(), rewriteMu: newTurn(), domainMu: newTurn(), fillMu: newTurn()}
	s.own = chconn.NewOwner(pools[2], s.db, "flowdata_owner", "Flow Data", ErrInUse, ErrLostOwnership)
	s.long = chconn.NewPatient(long, s.own)
	if err := s.init(ctx, v[chconn.User]); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) init(ctx context.Context, user string) error {
	if err := chconn.CheckRights(ctx, s.read, user, "Flow Data"); err != nil {
		return err
	}
	var exists uint64
	if err := s.write.QueryRow(ctx, `SELECT count() FROM system.databases WHERE name = ?`, s.db).Scan(&exists); err != nil {
		return fmt.Errorf("Flow Data: %w", err)
	}
	if exists == 0 {
		if err := s.write.Exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+s.db+"`"); err != nil {
			return fmt.Errorf("Flow Data: creating database %s: %w", s.db, err)
		}
	}
	if err := s.own.Claim(ctx); err != nil {
		return err
	}
	// A previous run may have died with a fill mutation queued; its scratch table goes next.
	if err := s.killFillMutations(ctx); err != nil {
		return err
	}
	if err := s.dropStaging(ctx); err != nil {
		return err
	}
	// What an earlier run left running ends before the migrations, which would fill DNS Names
	// beside it.
	if err := chconn.EndStatements(ctx, s.read, s.db, "Flow Data", s.dnsNamesFill()...); err != nil {
		return err
	}
	if err := s.migrate(ctx); err != nil {
		return err
	}
	if err := s.loadASNNames(ctx); err != nil {
		return err
	}
	return s.loadTopRemoteBuilt(ctx)
}

// Close releases the claim and closes the connections.
func (s *Store) Close() error {
	s.own.Release()
	s.closeOnce.Do(func() {
		for _, p := range s.pools {
			p.Close()
		}
	})
	return nil
}

// Name is "clickhouse".
func (s *Store) Name() string { return "clickhouse" }

func (s *Store) qual(name string) string { return "`" + s.db + "`." + name }

// table is the qualified name of a Table's ClickHouse table.
func (s *Store) table(sp *spec) string { return s.qual(sp.name) }

// stagingName is a new name for a staging table of table name. A statement that was given
// up on can still run on the server later, and must not find the staging table of another use.
func (s *Store) stagingName(name string) string {
	return s.qual(fmt.Sprintf("stg_%s_%d_%s", s.own.Instance(), s.stages.Add(1), name))
}

// Extra tables, besides the one of each Table.
const (
	tblASN    = "asn_owners"
	tblSeen   = "first_seen"
	tblMarker = "markers"
	tblBuilt  = "top_remote_built"
)

// migrations are Flow Data's schema track, recorded in flowdata_migrations. Never edit an
// applied one; add a new one. Every statement must be safe to run again.
func (s *Store) migrations() [][]string {
	// Migration 1 is frozen as the text it was when it shipped: a later change to a table
	// has to be a new migration, or fresh and upgraded databases would differ.
	// TestMigrationOneIsFrozen fails when specs and this file part.
	var one []string
	for _, stmt := range strings.Split(migration1, "\n;;\n") {
		if stmt = strings.TrimSpace(stmt); stmt != "" {
			one = append(one, strings.ReplaceAll(stmt, "{db}", s.db))
		}
	}
	one = append(one,
		`CREATE TABLE IF NOT EXISTS `+s.qual(tblASN)+` (asn UInt32, name String, updated DateTime64(6, 'UTC')) ENGINE = ReplacingMergeTree(updated) ORDER BY asn`,
		`CREATE TABLE IF NOT EXISTS `+s.qual(tblSeen)+` (mac String, dimension LowCardinality(String), value String,
			first_seen SimpleAggregateFunction(min, DateTime64(6, 'UTC')), last_seen SimpleAggregateFunction(max, DateTime64(6, 'UTC')))
			ENGINE = AggregatingMergeTree ORDER BY (mac, dimension, value)`,
		`CREATE TABLE IF NOT EXISTS `+s.qual(tblMarker)+` (key String, value String, version UInt64) ENGINE = ReplacingMergeTree(version) ORDER BY key`,
		`CREATE TABLE IF NOT EXISTS `+s.qual(tblBuilt)+` (granularity LowCardinality(String), period DateTime64(6, 'UTC'), built_at DateTime64(6, 'UTC'))
			ENGINE = ReplacingMergeTree(built_at) ORDER BY (granularity, period)`,
	)
	// Migration 2 lets the inserts of Interface Counters and Device Health carry a
	// deduplication token, so a retry after a lost answer adds nothing.
	var two []string
	for _, t := range []string{"iface_minute", "iface_hour", "health_minute", "health_hour"} {
		two = append(two, `ALTER TABLE `+s.qual(t)+` MODIFY SETTING `+dedup)
	}
	// Migration 3 adds DNS Names (see dnsnames.go).
	return [][]string{one, two, s.dnsNamesMigration()}
}

func (s *Store) migrate(ctx context.Context) error {
	return chconn.Migrate(ctx, s.long, s.qual("flowdata_migrations"), "Flow Data", s.migrations())
}

// SchemaVersion returns the applied schema version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v uint32
	err := s.read.QueryRow(s.rctx(ctx), `SELECT max(version) FROM `+s.qual("flowdata_migrations")).Scan(&v)
	return int(v), err
}

// maxQuerySize is how long a read's text may be, in bytes. The driver writes bound values
// into the text, and a read may carry every address of a Host Label's prefix (thousands of
// rotating IPv6 addresses is over the server's default of 256 KiB).
const maxQuerySize = 64 << 20

// rctx adds the server-side limits every read gets.
func (s *Store) rctx(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithSettings(ch.Settings{"max_execution_time": readLimit, "max_query_size": maxQuerySize}))
}

// exportCtx is for an export, whose rows wait while what they feed is busy. By default the
// server ends a statement whose client takes nothing for 5 minutes (send_timeout). Two
// threads keep small what each of a day's exports holds on the server meanwhile.
func exportCtx(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithSettings(ch.Settings{
		"send_timeout": int(chconn.Limits[chconn.Export].Seconds()), "max_block_size": exportBatch, "max_threads": 2,
	}))
}

// insertCtx lets one insert block span any number of days.
func insertCtx(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithSettings(ch.Settings{"max_partitions_per_insert_block": 0}))
}

// owned fails when another Flowmon has taken the database over.
func (s *Store) owned() error { return s.own.Err() }

// dropStaging removes the staging tables an earlier run left behind. Only the owner of the
// database runs it. It doesn't wait for a swap that still reads one: EndStatements does.
func (s *Store) dropStaging(ctx context.Context) error {
	rows, err := s.write.Query(ctx, `SELECT name FROM system.tables WHERE database = ? AND startsWith(name, 'stg_')`, s.db)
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
		err := s.long.Exec(ctx, chconn.Cleanup, "DROP TABLE IF EXISTS "+s.qual("`"+n+"`"))
		if err != nil && !errors.Is(err, chconn.ErrTooLong) { // the next start tries again
			return err
		}
	}
	return nil
}

func dayStart(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

func partitionID(day time.Time) string { return dayStart(day).Format("20060102") }
