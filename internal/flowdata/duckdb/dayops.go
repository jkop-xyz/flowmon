package duckdb

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The day operations (flowdata.Days). Each flowdata.Table is kept in one of three ways:
// one DuckDB table per UTC day (raw Flows, DNS Queries, minute Rollups, Domain Rollups and
// Interface Counters), one table per month (the hour ones), or one table whose rows carry
// their time (Top Remote IPs, Device Health). A day is a whole table, or the rows of a
// table that fall in it.

const exportBatch = 10_000

func dayStart(day time.Time) time.Time { return day.UTC().Truncate(24 * time.Hour) }

// partition says where a day of a Table lives.
type partition struct {
	name string
	// catalog is the table listing name, "" when the table is shared and never dropped.
	catalog string
	// where selects the day's rows of a shared table; "" when the table is the day.
	where string
	args  []any
	// monthly is set when the table holds a whole month; its last day drops it.
	monthly bool
	// exists is set when the table has been created.
	exists bool
}

func (s *Store) partition(t flowdata.Table, day time.Time) (partition, error) {
	day = dayStart(day)
	rng := func(col string) (string, []any) {
		return col + ` >= ? AND ` + col + ` < ?`, []any{day, day.Add(24 * time.Hour)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	whole := func(name, catalog string, known map[string]bool) partition {
		return partition{name: name, catalog: catalog, exists: known[name]}
	}
	monthly := func(g flowdata.Granularity, table func(flowdata.Granularity, time.Time) string, catalog string, known map[string]bool) partition {
		name := table(g, g.Period(day))
		w, a := rng("bucket")
		return partition{name: name, catalog: catalog, where: w, args: a, monthly: g == flowdata.Hour, exists: known[name]}
	}
	switch t {
	case flowdata.TableFlows:
		return whole(dayTable(day), "flow_days", s.days), nil
	case flowdata.TableDNS:
		return whole(dnsTable(day), "dns_days", s.dnsDays), nil
	case flowdata.TableRollupMinute:
		return whole(rollupTable(flowdata.Minute, day), "rollup_partitions", s.rollups), nil
	case flowdata.TableRollupHour:
		return monthly(flowdata.Hour, rollupTable, "rollup_partitions", s.rollups), nil
	case flowdata.TableDomainMinute:
		return whole(domainTable(flowdata.Minute, day), "domain_rollup_partitions", s.domainRollups), nil
	case flowdata.TableDomainHour:
		return monthly(flowdata.Hour, domainTable, "domain_rollup_partitions", s.domainRollups), nil
	case flowdata.TableIfaceMinute:
		return whole(ifaceTable(flowdata.Minute, day), "iface_partitions", s.ifaceTables), nil
	case flowdata.TableIfaceHour:
		return monthly(flowdata.Hour, ifaceTable, "iface_partitions", s.ifaceTables), nil
	case flowdata.TableTopRemoteHour, flowdata.TableTopRemoteDay:
		w, a := rng("period")
		gran := "hour"
		if t == flowdata.TableTopRemoteDay {
			gran = "day"
		}
		return partition{name: "top_remote", where: `granularity = ? AND ` + w, args: append([]any{gran}, a...), exists: true}, nil
	case flowdata.TableHealthMinute, flowdata.TableHealthHour:
		w, a := rng("bucket")
		return partition{name: string(t), where: w, args: a, exists: true}, nil
	case flowdata.TableSNMPHour:
		w, a := rng("hour")
		return partition{name: string(t), where: w, args: a, exists: true}, nil
	}
	return partition{}, fmt.Errorf("unknown table %q", t)
}

// Days lists the days a partition of t exists for.
func (s *Store) Days(ctx context.Context, t flowdata.Table) ([]time.Time, error) {
	var out []time.Time
	add := func(names map[string]bool, parse func(string) (flowdata.Granularity, time.Time, bool), want flowdata.Granularity) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for name := range names {
			g, p, ok := parse(name)
			if !ok || g != want {
				continue
			}
			if g == flowdata.Hour {
				for d := p; d.Before(g.PeriodEnd(p)); d = d.Add(24 * time.Hour) {
					out = append(out, d)
				}
			} else {
				out = append(out, p)
			}
		}
	}
	switch t {
	case flowdata.TableFlows:
		s.mu.Lock()
		for name := range s.days {
			if d, ok := rawDay(name); ok {
				out = append(out, d.UTC())
			}
		}
		s.mu.Unlock()
	case flowdata.TableDNS:
		s.mu.Lock()
		for name := range s.dnsDays {
			if d, ok := dnsDay(name); ok {
				out = append(out, d.UTC())
			}
		}
		s.mu.Unlock()
	case flowdata.TableRollupMinute:
		add(s.rollups, parseRollupTable, flowdata.Minute)
	case flowdata.TableRollupHour:
		add(s.rollups, parseRollupTable, flowdata.Hour)
	case flowdata.TableDomainMinute:
		add(s.domainRollups, parseDomainTable, flowdata.Minute)
	case flowdata.TableDomainHour:
		add(s.domainRollups, parseDomainTable, flowdata.Hour)
	case flowdata.TableIfaceMinute:
		add(s.ifaceTables, parseIfaceTable, flowdata.Minute)
	case flowdata.TableIfaceHour:
		add(s.ifaceTables, parseIfaceTable, flowdata.Hour)
	case flowdata.TableTopRemoteHour, flowdata.TableTopRemoteDay, flowdata.TableHealthMinute, flowdata.TableHealthHour, flowdata.TableSNMPHour:
		col := "bucket"
		if t == flowdata.TableSNMPHour {
			col = "hour"
		}
		q, args := `SELECT DISTINCT date_trunc('day', `+col+`) FROM `+string(t)+` ORDER BY 1`, []any(nil)
		if t == flowdata.TableTopRemoteHour || t == flowdata.TableTopRemoteDay {
			gran := "hour"
			if t == flowdata.TableTopRemoteDay {
				gran = "day"
			}
			q, args = `SELECT DISTINCT date_trunc('day', period) FROM top_remote WHERE granularity = ? ORDER BY 1`, []any{gran}
		}
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var d time.Time
			if err := rows.Scan(&d); err != nil {
				return nil, err
			}
			out = append(out, d.UTC())
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown table %q", t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out, nil
}

// Counts says whether t has a Flow, or a poll, in a bucket in [from, to).
func (s *Store) Counts(ctx context.Context, t flowdata.Table, from, to time.Time) (bool, error) {
	var tables []string
	what := "flows"
	switch t {
	case flowdata.TableIfaceHour:
		tables, what = s.tablesOf(s.ifaceTables, ifaceTable, flowdata.Hour, from, to), "seconds"
	case flowdata.TableHealthHour:
		tables, what = []string{string(t)}, "n"
	case flowdata.TableRollupMinute:
		tables = s.rollupTablesFor(flowdata.Minute, from, to)
	case flowdata.TableRollupHour:
		tables = s.rollupTablesFor(flowdata.Hour, from, to)
	case flowdata.TableDomainMinute:
		tables = s.tablesOf(s.domainRollups, domainTable, flowdata.Minute, from, to)
	case flowdata.TableDomainHour:
		tables = s.tablesOf(s.domainRollups, domainTable, flowdata.Hour, from, to)
	default:
		return false, fmt.Errorf("%s doesn't say what it counts", t)
	}
	for _, name := range tables {
		var held bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+name+` WHERE bucket >= $1 AND bucket < $2 AND `+what+` > 0)`, from.UTC(), to.UTC()).Scan(&held); err != nil || held {
			return held, err
		}
	}
	return false, nil
}

// NewestReceived is the latest arrival time in any raw day table.
func (s *Store) NewestReceived(ctx context.Context) (time.Time, error) {
	s.mu.Lock()
	var parts []string
	for name := range s.days {
		if _, ok := rawDay(name); ok {
			parts = append(parts, `SELECT max(received) AS r FROM `+name)
		}
	}
	s.mu.Unlock()
	if len(parts) == 0 {
		return time.Time{}, nil
	}
	var newest sql.NullTime
	q := `SELECT max(r) FROM (` + strings.Join(parts, ` UNION ALL `) + `)`
	if err := s.db.QueryRowContext(ctx, q).Scan(&newest); err != nil {
		return time.Time{}, fmt.Errorf("finding the newest stored arrival: %w", err)
	}
	return newest.Time.UTC(), nil
}

func parseRollupTable(name string) (flowdata.Granularity, time.Time, bool) {
	if rest, ok := strings.CutPrefix(name, "rollup_hour_"); ok {
		p, err := time.Parse("200601", rest)
		return flowdata.Hour, p, err == nil
	}
	if rest, ok := strings.CutPrefix(name, "rollup_minute_"); ok {
		p, err := time.Parse("20060102", rest)
		return flowdata.Minute, p, err == nil
	}
	return "", time.Time{}, false
}

func (p partition) selectFrom(cols string) (string, []any) {
	q := `SELECT ` + cols + ` FROM ` + p.name
	if p.where != "" {
		q += ` WHERE ` + p.where
	}
	return q, p.args
}

// CountDay counts the rows of day. The partial rows of a table that isn't compacted are
// counted once per key, as Compact would leave them.
func (s *Store) CountDay(ctx context.Context, t flowdata.Table, day time.Time) (int64, error) {
	p, err := s.partition(t, day)
	if err != nil || !p.exists {
		return 0, err
	}
	q, args := p.selectFrom(`count(*)`)
	s.mu.Lock()
	partial := s.dirty[p.name]
	s.mu.Unlock()
	if keys := mergeKeys(t); partial && keys != "" {
		q, args = p.selectFrom(`DISTINCT ` + keys)
		q = `SELECT count(*) FROM (` + q + `)`
	}
	var n int64
	err = s.db.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

// mergeKeys are the columns that rows Compact merges into one have in common; "" for a Table
// it leaves alone.
func mergeKeys(t flowdata.Table) string {
	switch t {
	case flowdata.TableRollupMinute, flowdata.TableRollupHour:
		return rollupGroupColumns
	case flowdata.TableDomainMinute, flowdata.TableDomainHour:
		return domainKeyColumns
	case flowdata.TableIfaceMinute, flowdata.TableIfaceHour:
		return ifaceKeyColumns
	}
	return ""
}

// ExportDay streams the rows of day.
func (s *Store) ExportDay(ctx context.Context, t flowdata.Table, day time.Time, yield func([]flowdata.Row) error) error {
	p, err := s.partition(t, day)
	if err != nil || !p.exists {
		return err
	}
	return export(ctx, s.db, p, yield)
}

type queryer interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

func export(ctx context.Context, db queryer, p partition, yield func([]flowdata.Row) error) error {
	q, args := p.selectFrom(`*`)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("exporting %s: %w", p.name, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	batch := make([]flowdata.Row, 0, exportBatch)
	for rows.Next() {
		row := make(flowdata.Row, len(cols))
		ptrs := make([]any, len(cols))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range row {
			row[i] = exportValue(v)
		}
		batch = append(batch, row)
		if len(batch) == exportBatch {
			if err := yield(batch); err != nil {
				return err
			}
			batch = make([]flowdata.Row, 0, exportBatch)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		return yield(batch)
	}
	return nil
}

// exportValue turns what DuckDB scans into the Go values flowdata.Row promises.
func exportValue(v any) any {
	switch v := v.(type) {
	case time.Time:
		return v.UTC()
	case []any:
		out := make([]string, len(v))
		for i, e := range v {
			out[i], _ = e.(string)
		}
		return out
	}
	return v
}

func importValue(v any) any {
	if l, ok := v.([]string); ok {
		out := make([]any, len(l))
		for i, e := range l {
			out[i] = e
		}
		return out
	}
	return v
}

// create makes the table of a day if it doesn't exist.
func (s *Store) create(ctx context.Context, t flowdata.Table, day time.Time) (string, error) {
	day = dayStart(day)
	switch t {
	case flowdata.TableFlows:
		return s.ensureDay(ctx, day)
	case flowdata.TableDNS:
		return s.ensureDNSDay(ctx, day)
	case flowdata.TableRollupMinute:
		return s.ensureRollup(ctx, flowdata.Minute, day)
	case flowdata.TableRollupHour:
		return s.ensureRollup(ctx, flowdata.Hour, flowdata.Hour.Period(day))
	case flowdata.TableDomainMinute:
		return s.ensureDomainRollup(ctx, flowdata.Minute, day)
	case flowdata.TableDomainHour:
		return s.ensureDomainRollup(ctx, flowdata.Hour, flowdata.Hour.Period(day))
	case flowdata.TableIfaceMinute:
		return s.ensureIfaceTable(ctx, flowdata.Minute, day)
	case flowdata.TableIfaceHour:
		return s.ensureIfaceTable(ctx, flowdata.Hour, flowdata.Hour.Period(day))
	case flowdata.TableTopRemoteHour, flowdata.TableTopRemoteDay:
		return "top_remote", nil
	}
	return string(t), nil
}

// appendRows appends rows of a stream to table name.
func (s *Store) appendRows(ctx context.Context, name string, rows flowdata.Rows) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return rows(func(batch []flowdata.Row) error { return appendTo(conn, name, batch) })
}

// afterImport updates what the engine keeps about a table that rows were added to.
func (s *Store) afterImport(t flowdata.Table, name string, day time.Time) {
	switch t {
	case flowdata.TableFlows:
		s.markTopDirtyFrom(dayStart(day))
	case flowdata.TableRollupMinute, flowdata.TableRollupHour, flowdata.TableDomainMinute, flowdata.TableDomainHour,
		flowdata.TableIfaceMinute, flowdata.TableIfaceHour:
		s.mu.Lock()
		s.dirty[name] = true
		s.mu.Unlock()
	}
}

// ImportDay adds rows to day.
func (s *Store) ImportDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	s.file.Lock()
	defer s.file.Unlock()
	if t == flowdata.TableSNMPHour {
		return s.importSNMPHours(ctx, rows)
	}
	name, err := s.create(ctx, t, day)
	if err != nil {
		return err
	}
	if err := s.appendRows(ctx, name, rows); err != nil {
		return err
	}
	if t == flowdata.TableDNS {
		if err := s.rebuildDNSNamesTx(ctx, name); err != nil {
			return err
		}
	}
	s.afterImport(t, name, day)
	return nil
}

// rebuildDNSNamesTx rebuilds the DNS Names of raw DNS day table raw in a transaction of its own.
func (s *Store) rebuildDNSNamesTx(ctx context.Context, raw string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := rebuildDNSNames(ctx, tx, raw); err != nil {
		return err
	}
	return tx.Commit()
}

// ReplaceDay makes day exactly rows. They are built beside the day without the write lock,
// which is taken only for the swap at the end.
func (s *Store) ReplaceDay(ctx context.Context, t flowdata.Table, day time.Time, rows flowdata.Rows) error {
	stg := &staging{s: s, key: dayKey{t, dayStart(day)}}
	defer stg.drop(ctx)
	if err := rows(func(batch []flowdata.Row) error { return stg.add(ctx, batch) }); err != nil {
		return err
	}
	s.file.Lock()
	defer s.file.Unlock()
	return stg.swap(ctx, nil)
}

// RewriteDay passes day through rw while writes to it go on. The rows the day has at the
// start are read from one transaction's snapshot and built beside the day without the write
// lock. Rows written since are kept in memory (arrivals) and added after each chunk, so few
// are left for the last step, which holds the lock while it adds them and swaps.
func (s *Store) RewriteDay(ctx context.Context, t flowdata.Table, day time.Time, rw flowdata.Rewrite) error {
	key := dayKey{t, dayStart(day)}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	stg := &staging{s: s, key: key}
	defer stg.drop(ctx)
	s.file.Lock()
	p, err := s.partition(t, key.day)
	if err == nil && p.exists {
		if err = begin(ctx, conn); err == nil {
			defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`) }()
			// The transaction's snapshot is taken when it first reads.
			var n int64
			err = conn.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM `+p.name+` LIMIT 1)`).Scan(&n)
		}
		if err == nil {
			// Made now, while the day's table is there to copy the columns of: retention may
			// drop the day before the first chunk.
			err = s.inTx(ctx, func(c *sql.Conn) error { return stg.create(ctx, c) })
		}
	}
	var arrival *flowdata.Arrival
	if err == nil {
		arrival = s.arrivals.Begin(key)
		defer s.arrivals.End(key)
	}
	s.file.Unlock()
	if err != nil {
		return fmt.Errorf("rewriting %s: %w", flowdata.PartitionName(t, key.day), err)
	}

	if p.exists {
		err := export(ctx, conn, p, func(batch []flowdata.Row) error {
			batch, err := rw.Rows(batch)
			if err != nil {
				return err
			}
			if err := stg.add(ctx, batch); err != nil {
				return err
			}
			return stg.add(ctx, rw.Arrived(arrival.Take()))
		})
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `ROLLBACK`); err != nil {
			return err
		}
	}
	if rw.Add != nil {
		if err := stg.add(ctx, rw.Add(false)); err != nil {
			return err
		}
	}
	if err := stg.add(ctx, rw.Arrived(arrival.Take())); err != nil {
		return err
	}

	s.file.Lock()
	defer s.file.Unlock()
	last := rw.Arrived(arrival.Take())
	if rw.Add != nil {
		last = append(last, rw.Add(true)...)
	}
	if now, err := s.partition(t, key.day); err != nil || p.exists && !now.exists {
		return err // the day was dropped meanwhile, and stays dropped
	}
	if err := stg.swap(ctx, last); err != nil {
		return err
	}
	if since, name := arrival.Fill(); name != nil {
		// These names were given to the rows that were swapped out.
		if _, err := s.fillDomainsLocked(ctx, p.name, since, name); err != nil {
			return fmt.Errorf("naming the Flows of %s again: %w", p.name, err)
		}
	}
	return nil
}

// dayKey is a day of a Table.
type dayKey struct {
	t   flowdata.Table
	day time.Time
}

// stageChunk is how many rows go into a staging table at once, in a transaction of their own
// under one hold of the write lock, so that other writes wait for one chunk at most. A
// checkpoint fails until RewriteDay has read the day, since its snapshot is open that long,
// and the write-ahead log grows meanwhile.
const stageChunk = 20_000

// staging holds the new rows of a day until they are swapped in: in memory while they fit
// in one chunk, then in a table beside the day's.
type staging struct {
	s     *Store
	key   dayKey
	table string // "" until there is one
	buf   []flowdata.Row
}

// stagingMark is what the name of a staging table has between its Table and its day.
const stagingMark = "_replace_"

// dropStagings drops the staging tables a crash left behind.
func (s *Store) dropStagings(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE contains(table_name, '_replace')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range names {
		if _, err := s.db.ExecContext(ctx, `DROP TABLE IF EXISTS `+n); err != nil {
			return fmt.Errorf("dropping %s: %w", n, err)
		}
	}
	return nil
}

// add takes rows, writing a chunk whenever there are more than one holds.
func (g *staging) add(ctx context.Context, rows []flowdata.Row) error {
	g.buf = append(g.buf, rows...)
	for len(g.buf) > stageChunk {
		if err := g.write(ctx, g.buf[:stageChunk]); err != nil {
			return err
		}
		g.buf = append(g.buf[:0:0], g.buf[stageChunk:]...)
	}
	return nil
}

func (g *staging) write(ctx context.Context, rows []flowdata.Row) error {
	if err := g.s.file.LockContext(ctx); err != nil {
		return err
	}
	defer g.s.file.Unlock()
	// The day's own table, which the staging table gets its columns from, is made before the
	// transaction: it commits on another connection.
	if g.table == "" {
		if _, err := g.s.create(ctx, g.key.t, g.key.day); err != nil {
			return err
		}
	}
	return g.s.inTx(ctx, func(conn *sql.Conn) error {
		if err := g.create(ctx, conn); err != nil {
			return err
		}
		return appendTo(conn, g.table, rows)
	})
}

// create makes the staging table unless there is one.
func (g *staging) create(ctx context.Context, conn *sql.Conn) error {
	if g.table != "" {
		return nil
	}
	live, err := g.s.create(ctx, g.key.t, g.key.day)
	if err != nil {
		return err
	}
	// Named after the Table, not its table: two Tables can be in one, and a store move
	// replaces both at once.
	name := string(g.key.t) + stagingMark + g.key.day.Format("20060102")
	for _, q := range []string{`DROP TABLE IF EXISTS ` + name, `CREATE TABLE ` + name + ` AS SELECT * FROM ` + live + ` WHERE false`} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("staging %s: %w", live, err)
		}
	}
	g.table = name
	return nil
}

// swap makes the staged rows and last the day, in one transaction. The write lock must be
// held.
func (g *staging) swap(ctx context.Context, last []flowdata.Row) error {
	s := g.s
	// This also makes the table of a day that is new, or was dropped since.
	live, err := s.create(ctx, g.key.t, g.key.day)
	if err != nil {
		return err
	}
	p, err := s.partition(g.key.t, g.key.day)
	if err != nil {
		return err
	}
	rest := append(g.buf, last...)
	err = s.inTx(ctx, func(conn *sql.Conn) error {
		exec := func(q string, args ...any) error {
			if _, err := conn.ExecContext(ctx, q, args...); err != nil {
				return fmt.Errorf("replacing %s: %w", live, err)
			}
			return nil
		}
		if p.where != "" {
			if err := exec(`DELETE FROM `+live+` WHERE `+p.where, p.args...); err != nil {
				return err
			}
			if g.table != "" {
				if err := exec(`INSERT INTO ` + live + ` SELECT * FROM ` + g.table); err != nil {
					return err
				}
			}
			return appendTo(conn, live, rest)
		}
		if err := g.create(ctx, conn); err != nil {
			return err
		}
		if err := appendTo(conn, g.table, rest); err != nil {
			return err
		}
		if err := exec(`DROP TABLE ` + live); err != nil {
			return err
		}
		if err := exec(`ALTER TABLE ` + g.table + ` RENAME TO ` + live); err != nil {
			return err
		}
		if g.key.t == flowdata.TableDNS {
			return rebuildDNSNames(ctx, conn, live)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if p.where == "" {
		g.table = "" // it is the day now
	}
	s.afterImport(g.key.t, live, g.key.day)
	return nil
}

// drop removes the staging table if it is still there: after a failure or, when the day is
// rows of a shared table, after the swap.
func (g *staging) drop(ctx context.Context) {
	if g.table == "" {
		return
	}
	g.s.file.Lock()
	defer g.s.file.Unlock()
	_, _ = g.s.db.ExecContext(context.WithoutCancel(ctx), `DROP TABLE IF EXISTS `+g.table)
}

// DropDay drops day. A raw day's daily Top Remote IPs list is built first.
func (s *Store) DropDay(ctx context.Context, t flowdata.Table, day time.Time) (bool, error) {
	day = dayStart(day)
	p, err := s.partition(t, day)
	if err != nil || !p.exists {
		return false, err
	}
	switch {
	case t == flowdata.TableTopRemoteHour || t == flowdata.TableTopRemoteDay:
		return true, s.dropTopRemoteDay(ctx, t, day, p)
	case p.where != "" && !p.monthly:
		s.file.Lock()
		defer s.file.Unlock()
		_, err := s.db.ExecContext(ctx, `DELETE FROM `+p.name+` WHERE `+p.where, p.args...)
		return true, err
	case p.monthly:
		// Rows of a month go with the month's last day, which is when the whole table is old.
		if day.Add(24*time.Hour).Day() != 1 {
			return false, nil
		}
	case t == flowdata.TableFlows:
		if err := s.buildDayTopBeforeDrop(ctx, day); err != nil {
			return false, err
		}
	case t == flowdata.TableDNS:
		return true, s.dropTable(ctx, p.name, p.catalog, dnsNamesOf(p.name))
	}
	return true, s.dropTable(ctx, p.name, p.catalog)
}

func (s *Store) dropTopRemoteDay(ctx context.Context, t flowdata.Table, day time.Time, p partition) error {
	s.file.Lock()
	defer s.file.Unlock()
	gran := p.args[0].(string)
	for _, q := range []string{`DELETE FROM top_remote WHERE ` + p.where, `DELETE FROM top_remote_built WHERE ` + p.where} {
		if _, err := s.db.ExecContext(ctx, q, p.args...); err != nil {
			return fmt.Errorf("Top Remote IPs retention: %w", err)
		}
	}
	s.mu.Lock()
	for per := range s.topBuilt {
		if per.gran == gran && !per.start().Before(day) && per.start().Before(day.Add(24*time.Hour)) {
			delete(s.topBuilt, per)
			delete(s.topDirty, per)
		}
	}
	s.mu.Unlock()
	return nil
}

// Size is what the Flow Store takes once space of dropped days is reusable.
func (s *Store) Size(ctx context.Context) (int64, error) {
	if err := s.file.Checkpoint(ctx); err != nil {
		return 0, fmt.Errorf("checkpoint: %w", err)
	}
	d, err := s.file.Disk(ctx)
	return d.Used, err
}

// rawDays returns the raw day tables whose day ends after from, oldest first.
func (s *Store) rawDays(from time.Time) []time.Time {
	days, _ := s.Days(context.Background(), flowdata.TableFlows)
	var out []time.Time
	for _, d := range days {
		if d.Add(24 * time.Hour).After(from) {
			out = append(out, d)
		}
	}
	return out
}
