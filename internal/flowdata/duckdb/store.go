// Package duckdb is the embedded DuckDB engine for Flow Data (internal/flowdata): raw
// Flows in one table per UTC day so retention can drop whole days, Rollups, Domain
// Rollups, Top Remote IPs, DNS Queries, Interface Counters and first-seen records. It
// shares the Flow Store's file (internal/duckfile) and keeps the tables it always had, so
// a file from before Flow Data was split from the state opens with no data migration.
package duckdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// preSplitVersion is the last version of the one track the Flow Store had before the split
// that has a Flow Data half. The release with log Rules went on to 30, which is state only.
const preSplitVersion = 29

// dataTable is the migration table of this engine's track.
const dataTable = "flowdata_migrations"

// Store is the DuckDB Flow Data engine. It is safe for concurrent use.
type Store struct {
	file *duckfile.File
	db   *sql.DB

	mu      sync.Mutex
	days    map[string]bool // raw day tables that exist, by name
	dnsDays map[string]bool // DNS Query day tables that exist, by name
	// domainRollups are the Domain Rollup tables that exist, by name.
	domainRollups map[string]bool
	// ifaceTables are the Interface Counter tables that exist, by name.
	ifaceTables map[string]bool
	rollups     map[string]bool   // Rollup tables that exist, by name
	dirty       map[string]bool   // Rollup tables written since the last compaction
	asns        map[uint32]string // ASN Owner names, as stored in asn_names

	topBuilt map[period]bool // Top Remote IPs periods built
	topDirty map[period]bool // built periods that Flows were added to since

	// beforeStateApply, set by tests, runs between writing Top Remote IPs state and applying it.
	beforeStateApply func()
	// beforeCommit, set by tests, fails a Write whose rows are appended.
	beforeCommit func() error

	capMu sync.Mutex

	// arrivals are the days being rewritten, and what is written to them meanwhile.
	arrivals flowdata.Arrivals[dayKey]
	// domainMu lets one job at a time work on Domain Rollups: the builder, or a recount
	// after a reprocess, which reads how far the builder got.
	domainMu sync.Mutex
}

// New applies pending Flow Data migrations to f and returns the engine on it. The caller
// closes f.
func New(ctx context.Context, f *duckfile.File) (*Store, error) {
	// A file from before the split has Flow Data tables and one track that stopped at
	// preSplitVersion, or at 30 (state only) in the release with log Rules: the state
	// track has since moved on without Flow Data.
	// Without Flow Data tables the file is new, or a crash stopped it after the state
	// track and before this one, and every Flow Data migration still has to run.
	baseline := 0
	if has, err := f.Has(ctx, "flow_days"); err != nil {
		return nil, err
	} else if has {
		baseline = min(f.LegacyVersion(), preSplitVersion)
	}
	if err := f.Migrate(ctx, "flow data", dataTable, baseline, migrations); err != nil {
		return nil, err
	}
	s := &Store{file: f, db: f.DB(),
		days: map[string]bool{}, dnsDays: map[string]bool{}, domainRollups: map[string]bool{}, ifaceTables: map[string]bool{}, rollups: map[string]bool{}, dirty: map[string]bool{}, asns: map[uint32]string{},
		topBuilt: map[period]bool{}, topDirty: map[period]bool{}}
	if err := s.dropStagings(ctx); err != nil {
		return nil, err
	}
	if err := s.loadDays(ctx); err != nil {
		return nil, err
	}
	if err := s.loadASNNames(ctx); err != nil {
		return nil, err
	}
	if err := s.loadTopRemoteBuilt(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadDays(ctx context.Context) error {
	for query, into := range map[string]map[string]bool{
		`SELECT table_name FROM flow_days`:                s.days,
		`SELECT table_name FROM dns_days`:                 s.dnsDays,
		`SELECT table_name FROM domain_rollup_partitions`: s.domainRollups,
		`SELECT table_name FROM iface_partitions`:         s.ifaceTables,
		`SELECT table_name FROM rollup_partitions`:        s.rollups,
	} {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			s.mu.Lock()
			into[name] = true
			s.mu.Unlock()
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	// Tables may hold uncompacted rows from before a restart.
	s.mu.Lock()
	for name := range s.rollups {
		s.dirty[name] = true
	}
	for name := range s.domainRollups {
		s.dirty[name] = true
	}
	for name := range s.ifaceTables {
		s.dirty[name] = true
	}
	s.mu.Unlock()
	return nil
}

// dayTable names the table for the UTC day of t.
func dayTable(t time.Time) string { return "flows_" + t.UTC().Format("20060102") }

// dayColumns is the day-table shape. Addresses are stored as text: readable, and fast
// enough at home-network scale.
const dayColumns = `(
	exporter VARCHAR NOT NULL,
	observation_domain UINTEGER NOT NULL,
	received TIMESTAMP NOT NULL,
	export_time TIMESTAMP NOT NULL,
	start_ts TIMESTAMP NOT NULL,
	end_ts TIMESTAMP NOT NULL,
	time_estimated BOOLEAN NOT NULL,
	src VARCHAR NOT NULL,
	dst VARCHAR NOT NULL,
	src_port USMALLINT NOT NULL,
	dst_port USMALLINT NOT NULL,
	protocol UTINYINT NOT NULL,
	post_nat_src VARCHAR,
	post_nat_dst VARCHAR,
	post_nat_src_port USMALLINT NOT NULL,
	post_nat_dst_port USMALLINT NOT NULL,
	bytes UBIGINT NOT NULL,
	packets UBIGINT NOT NULL,
	ingress_interface UINTEGER NOT NULL,
	egress_interface UINTEGER NOT NULL,
	direction UTINYINT NOT NULL,
	local_host VARCHAR,
	local_is_exporter_host BOOLEAN NOT NULL,
	peer VARCHAR,
	local_port USMALLINT NOT NULL,
	peer_port USMALLINT NOT NULL,
	fields BLOB NOT NULL,
	peer_country VARCHAR DEFAULT '',
	peer_asn UINTEGER DEFAULT 0,
	sampling_rate UINTEGER DEFAULT 0,
	local_mac VARCHAR DEFAULT '',
	peer_mac VARCHAR DEFAULT '',
	domain VARCHAR DEFAULT ''
)`

func (s *Store) ensureDay(ctx context.Context, day time.Time) (string, error) {
	name := dayTable(day)
	s.mu.Lock()
	exists := s.days[name]
	s.mu.Unlock()
	if exists {
		return name, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+name+` `+dayColumns); err != nil {
		return "", fmt.Errorf("creating %s: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO flow_days VALUES (?, ?) ON CONFLICT DO NOTHING`, day.UTC().Truncate(24*time.Hour), name); err != nil {
		return "", fmt.Errorf("registering %s: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.days[name] = true
	s.mu.Unlock()
	return name, nil
}

// Write appends Flows and their Rollup contributions in one transaction, so a try that fails
// leaves nothing behind and is made again (flowdata.KeepTrying). Each Flow goes into the
// table of the UTC day its End falls on. Rollup rows are pre-aggregated per batch; the same
// key can appear in many batches, so queries always sum, and Compact merges rows later.
// Because Rollups only add, late Flows are simply added too.
func (s *Store) Write(ctx context.Context, flows []flow.Flow) error {
	if len(flows) == 0 {
		return nil
	}
	parts := map[dayKey][]flowdata.Row{}
	for i := range flows {
		k := dayKey{flowdata.TableFlows, dayStart(flows[i].End)}
		parts[k] = append(parts[k], flowdata.FlowRow(&flows[i]))
	}
	for t, g := range map[flowdata.Table]flowdata.Granularity{flowdata.TableRollupMinute: flowdata.Minute, flowdata.TableRollupHour: flowdata.Hour} {
		acc := flowdata.NewRollupAcc(g, time.Time{})
		acc.Add(flows)
		for _, day := range acc.Days(maxDay) {
			parts[dayKey{t, day}] = acc.Take(day, true)
		}
	}

	return flowdata.KeepTrying(ctx, trouble, func() error { return s.writeRows(ctx, flows, parts) })
}

// trouble says whether a failed write is worth another try: when it ran out of time, or the
// disk or the memory is full.
func trouble(err error) flowdata.Trouble {
	if errors.Is(err, context.DeadlineExceeded) {
		return flowdata.Busy
	}
	var de *duckdb.Error
	if errors.As(err, &de) {
		switch de.Type {
		case duckdb.ErrorTypeIO, duckdb.ErrorTypeOutOfMemory, duckdb.ErrorTypeInterrupt, duckdb.ErrorTypeTransaction:
			return flowdata.Busy
		}
	}
	return flowdata.Refused
}

// writeRows stores flows, whose rows are parts, or nothing.
func (s *Store) writeRows(ctx context.Context, flows []flow.Flow, parts map[dayKey][]flowdata.Row) error {
	if err := s.file.LockContext(ctx); err != nil {
		return err
	}
	defer s.file.Unlock()
	ctx, cancel := context.WithTimeout(ctx, flowdata.WriteTimeout)
	defer cancel()
	names := map[dayKey]string{}
	for k := range parts {
		name, err := s.create(ctx, k.t, k.day)
		if err != nil {
			return err
		}
		names[k] = name
	}
	asns := s.changedASNNames(flows)
	err := s.inTx(ctx, func(conn *sql.Conn) error {
		for k, rows := range parts {
			if err := appendTo(conn, names[k], rows); err != nil {
				return err
			}
		}
		if s.beforeCommit != nil {
			if err := s.beforeCommit(); err != nil {
				return err
			}
		}
		return saveASNNames(ctx, conn, asns)
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	for asn, name := range asns {
		s.asns[asn] = name
	}
	for k := range parts {
		if k.t != flowdata.TableFlows {
			s.dirty[names[k]] = true
		}
	}
	s.mu.Unlock()
	s.markTopDirty(remoteSpans(flows))
	for k, rows := range parts {
		s.arrivals.Wrote(k, rows...)
	}
	s.arrivals.Landed(flows)
	return nil
}

// maxDay is after every day there is.
var maxDay = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// begin starts a transaction on conn. ctx doesn't interrupt it: a BEGIN that was carried out
// and reported as cancelled would leave conn in a transaction in the pool, for the next user.
func begin(ctx context.Context, conn *sql.Conn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := conn.ExecContext(context.WithoutCancel(ctx), `BEGIN TRANSACTION`)
	return err
}

// inTx runs fn in a transaction on one connection, which appenders need. ctx doesn't
// interrupt the commit, so an error always means nothing was stored.
func (s *Store) inTx(ctx context.Context, fn func(conn *sql.Conn) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := begin(ctx, conn); err != nil {
		return err
	}
	done := context.WithoutCancel(ctx)
	if err = fn(conn); err == nil {
		err = ctx.Err()
	}
	if err == nil {
		if _, err = conn.ExecContext(done, `COMMIT`); err == nil {
			return nil
		}
	}
	// A commit that failed has ended the transaction, and this then says so.
	_, _ = conn.ExecContext(done, `ROLLBACK`)
	return err
}

// appendTo appends rows to table name on conn, inside its transaction if it has one.
func appendTo(conn *sql.Conn, name string, rows []flowdata.Row) error {
	if len(rows) == 0 {
		return nil
	}
	return conn.Raw(func(dc any) error {
		app, err := duckdb.NewAppenderFromConn(duckfile.Native(dc), "", name)
		if err != nil {
			return fmt.Errorf("appender for %s: %w", name, err)
		}
		for _, r := range rows {
			vals := make([]driver.Value, len(r))
			for i, v := range r {
				vals[i] = importValue(v)
			}
			if err := app.AppendRow(vals...); err != nil {
				_ = app.Close()
				return fmt.Errorf("appending to %s: %w", name, err)
			}
		}
		if err := app.Close(); err != nil {
			return fmt.Errorf("flushing %s: %w", name, err)
		}
		return nil
	})
}

// Follow calls see with the Flows of every Write that lands, under the write lock.
func (s *Store) Follow(see func([]flow.Flow)) (stop func()) { return s.arrivals.Follow(see) }

// remoteSpans returns the time each Flow with a Remote IP is spread over.
func remoteSpans(flows []flow.Flow) []rollupSpan {
	var out []rollupSpan
	for i := range flows {
		f := &flows[i]
		if f.Direction != flow.DirectionInbound && f.Direction != flow.DirectionOutbound {
			continue
		}
		start, end := f.Start.UTC(), f.End.UTC()
		if d := end.Sub(start); d <= 0 || d > rollup.MaxSpread {
			start = end
		}
		out = append(out, rollupSpan{start, end})
	}
	return out
}

func (s *Store) loadASNNames(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT asn, name FROM asn_names`)
	if err != nil {
		return fmt.Errorf("loading ASN names: %w", err)
	}
	defer rows.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for rows.Next() {
		var asn uint32
		var name string
		if err := rows.Scan(&asn, &name); err != nil {
			return err
		}
		s.asns[asn] = name
	}
	return rows.Err()
}

// changedASNNames returns the ASN Owner names in flows that are new or changed. Names are
// kept per ASN, latest wins, rather than on every Flow.
func (s *Store) changedASNNames(flows []flow.Flow) map[uint32]string {
	changed := map[uint32]string{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range flows {
		f := &flows[i]
		if f.PeerASN != 0 && f.PeerASNOrg != "" && s.asns[f.PeerASN] != f.PeerASNOrg {
			changed[f.PeerASN] = f.PeerASNOrg
		}
	}
	return changed
}

func saveASNNames(ctx context.Context, conn *sql.Conn, names map[uint32]string) error {
	now := time.Now().UTC()
	for asn, name := range names {
		if _, err := conn.ExecContext(ctx, `INSERT INTO asn_names VALUES (?, ?, ?)
			ON CONFLICT (asn) DO UPDATE SET name = excluded.name, updated = excluded.updated`, asn, name, now); err != nil {
			return fmt.Errorf("saving ASN names: %w", err)
		}
	}
	return nil
}

// ASNName returns the stored ASN Owner name for asn, or "".
func (s *Store) ASNName(asn uint32) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asns[asn]
}

// tablesFor returns the existing day tables that can hold Flows overlapping [from, to).
// Flows are filed by end time and last at most a few active timeouts, so the day after
// to is included for Flows that started in range and ended after it.
func (s *Store) tablesFor(from, to time.Time) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for d := from.UTC().Truncate(24 * time.Hour); !d.After(to.Add(time.Hour)); d = d.Add(24 * time.Hour) {
		if name := dayTable(d); s.days[name] {
			out = append(out, name)
		}
	}
	return out
}

var (
	_ flowdata.Store          = (*Store)(nil)
	_ flowdata.ReprocessStore = (*Store)(nil)
)
