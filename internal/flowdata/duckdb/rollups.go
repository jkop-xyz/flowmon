package duckdb

import (
	"context"
	"database/sql/driver"
	"fmt"
	"sort"
	"strings"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

func rollupTable(g flowdata.Granularity, p time.Time) string {
	if g == flowdata.Hour {
		return "rollup_hour_" + p.Format("200601")
	}
	return "rollup_minute_" + p.Format("20060102")
}

const rollupColumns = `(
	bucket TIMESTAMP NOT NULL,
	exporter VARCHAR NOT NULL,
	local_host VARCHAR NOT NULL,
	local_is_exporter_host BOOLEAN NOT NULL,
	peer_kind UTINYINT NOT NULL,
	peer_local_host VARCHAR NOT NULL,
	peer_asn UINTEGER NOT NULL,
	peer_country VARCHAR NOT NULL,
	protocol UTINYINT NOT NULL,
	service_port USMALLINT NOT NULL,
	bytes_rx DOUBLE NOT NULL,
	bytes_tx DOUBLE NOT NULL,
	packets_rx DOUBLE NOT NULL,
	packets_tx DOUBLE NOT NULL,
	flows UBIGINT NOT NULL,
	estimated_rx DOUBLE DEFAULT 0,
	estimated_tx DOUBLE DEFAULT 0,
	local_mac VARCHAR DEFAULT ''
)`

// rollupKeyColumns are the grouping columns, in table order.
const rollupKeyColumns = `bucket, exporter, local_host, local_is_exporter_host, peer_kind, peer_local_host, peer_asn, peer_country, protocol, service_port`

// rollupGroupColumns are every grouping column: the key, and the Local Host's Device,
// which migration 16 added at the end of the table.
const rollupGroupColumns = rollupKeyColumns + `, local_mac`

func (s *Store) ensureRollup(ctx context.Context, g flowdata.Granularity, period time.Time) (string, error) {
	name := rollupTable(g, period)
	s.mu.Lock()
	exists := s.rollups[name]
	s.mu.Unlock()
	if exists {
		return name, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+name+` `+rollupColumns); err != nil {
		return "", fmt.Errorf("creating %s: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rollup_partitions VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, string(g), period, name); err != nil {
		return "", fmt.Errorf("registering %s: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.rollups[name] = true
	s.mu.Unlock()
	return name, nil
}

// writeRollups appends the Rollup contributions of flows. Rows are pre-aggregated per
// batch; the same key can appear in many batches, so queries always sum, and Compact
// merges rows later. Because Rollups only add, late Flows are simply added too.
// Contributions to buckets before minBucket are skipped (reprocessing keeps those).
func (s *Store) writeRollups(ctx context.Context, dc driver.Conn, flows []flow.Flow, minBucket time.Time) error {
	for _, g := range []flowdata.Granularity{flowdata.Minute, flowdata.Hour} {
		var rows []rollup.Row
		for i := range flows {
			for _, r := range rollup.Contributions(&flows[i], g.Bucket()) {
				if !r.Key.Bucket.Before(minBucket) {
					rows = append(rows, r)
				}
			}
		}
		byTable := map[string][]rollup.Key{}
		agg := rollup.Aggregate(rows)
		for k := range agg {
			name, err := s.ensureRollup(ctx, g, g.Period(k.Bucket))
			if err != nil {
				return err
			}
			byTable[name] = append(byTable[name], k)
		}
		names := make([]string, 0, len(byTable))
		for n := range byTable {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			app, err := duckdb.NewAppenderFromConn(dc, "", name)
			if err != nil {
				return fmt.Errorf("appender for %s: %w", name, err)
			}
			for _, k := range byTable[name] {
				m := agg[k]
				if err := app.AppendRow(k.Bucket, k.Exporter, k.LocalHost, k.LocalIsExporterHost, uint8(k.PeerKind), k.PeerLocalHost,
					k.PeerASN, k.PeerCountry, k.Protocol, k.ServicePort, m.BytesRx, m.BytesTx, m.PacketsRx, m.PacketsTx, m.Flows,
					m.EstimatedRx, m.EstimatedTx, k.LocalMAC); err != nil {
					_ = app.Close()
					return fmt.Errorf("appending to %s: %w", name, err)
				}
			}
			if err := app.Close(); err != nil {
				return fmt.Errorf("flushing %s: %w", name, err)
			}
			s.mu.Lock()
			s.dirty[name] = true
			s.mu.Unlock()
		}
	}
	return nil
}

// Compact merges the partial rows each write batch appends, so every key has one row
// per bucket again. It rewrites only tables written to since the last compaction.
func (s *Store) Compact(ctx context.Context) error {
	s.mu.Lock()
	var names []string
	for n := range s.dirty {
		names = append(names, n)
	}
	s.dirty = map[string]bool{}
	s.mu.Unlock()
	sort.Strings(names)

	for _, name := range names {
		compact := s.compactTable
		if _, _, ok := parseDomainTable(name); ok {
			compact = s.compactDomainTable
		}
		if _, _, ok := parseIfaceTable(name); ok {
			compact = s.compactIfaceTable
		}
		if err := compact(ctx, name); err != nil {
			s.mu.Lock()
			s.dirty[name] = true // try again next time
			s.mu.Unlock()
			return err
		}
	}
	return nil
}

func (s *Store) compactTable(ctx context.Context, name string) error {
	// Writes and compaction exclude each other, so no row appended mid-rewrite is lost.
	s.file.Lock()
	defer s.file.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	tmp := name + "_compact"
	stmts := []string{
		`DROP TABLE IF EXISTS ` + tmp,
		`CREATE TABLE ` + tmp + ` ` + rollupColumns,
		`INSERT INTO ` + tmp + ` (` + rollupKeyColumns + `, bytes_rx, bytes_tx, packets_rx, packets_tx, flows, estimated_rx, estimated_tx, local_mac)
			SELECT ` + rollupKeyColumns + `, sum(bytes_rx), sum(bytes_tx), sum(packets_rx), sum(packets_tx), sum(flows)::UBIGINT,
			sum(estimated_rx), sum(estimated_tx), local_mac
			FROM ` + name + ` GROUP BY ` + rollupGroupColumns,
		`DROP TABLE ` + name,
		`ALTER TABLE ` + tmp + ` RENAME TO ` + name,
	}
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("compacting %s: %w", name, err)
		}
	}
	return tx.Commit()
}

// rawDay parses a raw day table's name.
func rawDay(name string) (time.Time, bool) {
	if !strings.HasPrefix(name, "flows_") {
		return time.Time{}, false
	}
	day, err := time.Parse("20060102", name[len("flows_"):])
	return day, err == nil
}

// buildDayTopBeforeDrop builds a raw day's daily Top Remote IPs unless they are built
// and current: once its Flows are gone they can't be.
func (s *Store) buildDayTopBeforeDrop(ctx context.Context, day time.Time) error {
	p := period{"day", day.Unix()}
	s.mu.Lock()
	built := s.topBuilt[p] && !s.topDirty[p]
	s.mu.Unlock()
	if built {
		return nil
	}
	return s.buildTopRemote(ctx, p)
}

// dropTable drops a raw day or Rollup table, and the tables also that go with it, and
// removes it from its catalog.
func (s *Store) dropTable(ctx context.Context, name, catalog string, also ...string) error {
	s.file.Lock()
	err := func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, t := range append([]string{name}, also...) {
			if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+t); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+catalog+` WHERE table_name = ?`, name); err != nil {
			return err
		}
		return tx.Commit()
	}()
	s.file.Unlock()
	if err != nil {
		return fmt.Errorf("dropping %s: %w", name, err)
	}
	s.mu.Lock()
	delete(s.days, name)
	delete(s.dnsDays, name)
	delete(s.domainRollups, name)
	delete(s.ifaceTables, name)
	delete(s.rollups, name)
	delete(s.dirty, name)
	s.mu.Unlock()
	return nil
}

// rollupTablesFor returns the existing tables of granularity g covering [from, to).
func (s *Store) rollupTablesFor(g flowdata.Granularity, from, to time.Time) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for p := g.Period(from); p.Before(to); p = g.PeriodEnd(p) {
		if name := rollupTable(g, p); s.rollups[name] {
			out = append(out, name)
		}
	}
	return out
}
