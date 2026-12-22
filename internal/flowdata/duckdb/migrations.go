package duckdb

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
)

// migrations are Flow Data's schema track, recorded in flowdata_migrations. Never edit an
// applied migration; add a new one. Changes to a day-table shape must also alter every
// existing day table.
//
// The first 29 are the Flow Data halves of the migrations the Flow Store had before it
// was split into Flow Data and state (internal/flowstore keeps the other halves, with
// the same numbers). A file from before the split starts this track at the version its
// old track had reached (duckfile.File.LegacyVersion), capped at 29, so none of them run
// again. The release with log Rules reached 30, but its 30 is state only.
var migrations = []duckfile.Migration{
	// 1: catalogue of day tables.
	duckfile.Stmt(`CREATE TABLE flow_days (day DATE PRIMARY KEY, table_name VARCHAR NOT NULL UNIQUE)`),
	// 2: catalogue of Rollup tables (minute: one per day, hour: one per month).
	duckfile.Stmt(`CREATE TABLE rollup_partitions (granularity VARCHAR NOT NULL, period DATE NOT NULL, table_name VARCHAR NOT NULL UNIQUE, PRIMARY KEY (granularity, period))`),
	// 3-7: exporters, interface mappings and roles, classification changes and SNMP
	// settings are state.
	nothing, nothing, nothing, nothing, nothing,
	// 8: SNMP interface counter deltas per hour, for Reconciliation.
	duckfile.Stmt(`CREATE TABLE snmp_hours (
		exporter VARCHAR NOT NULL,
		if_name VARCHAR NOT NULL,
		hour TIMESTAMP NOT NULL,
		in_octets UBIGINT NOT NULL,
		out_octets UBIGINT NOT NULL,
		in_packets UBIGINT NOT NULL,
		out_packets UBIGINT NOT NULL,
		complete BOOLEAN NOT NULL,
		PRIMARY KEY (exporter, if_name, hour)
	)`),
	// 9: GeoIP enrichment of the Peer on every raw Flow, and ASN Owner names.
	func(ctx context.Context, tx *sql.Tx) error {
		tables, err := duckfile.Strings(ctx, tx, `SELECT table_name FROM flow_days`)
		if err != nil {
			return err
		}
		for _, t := range tables {
			for _, q := range []string{
				`ALTER TABLE ` + t + ` ADD COLUMN peer_country VARCHAR DEFAULT ''`,
				`ALTER TABLE ` + t + ` ADD COLUMN peer_asn UINTEGER DEFAULT 0`,
			} {
				if _, err := tx.ExecContext(ctx, q); err != nil {
					return fmt.Errorf("%s: %w", t, err)
				}
			}
		}
		_, err = tx.ExecContext(ctx, `CREATE TABLE asn_names (asn UINTEGER PRIMARY KEY, name VARCHAR NOT NULL, updated TIMESTAMP NOT NULL)`)
		return err
	},
	// 10: Top Remote IPs, per hour and per day, and which periods have been built.
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{topRemoteMigration, topRemoteBuiltMigration} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 11: collection settings are state.
	nothing,
	// 12: sampling. Raw Flows keep the rate their counts were scaled by; Rollups and Top
	// Remote IPs keep how much of their bytes are such estimates.
	func(ctx context.Context, tx *sql.Tx) error {
		var alters []string
		days, err := duckfile.Strings(ctx, tx, `SELECT table_name FROM flow_days`)
		if err != nil {
			return err
		}
		for _, t := range days {
			alters = append(alters, `ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS sampling_rate UINTEGER DEFAULT 0`)
		}
		rollups, err := duckfile.Strings(ctx, tx, `SELECT table_name FROM rollup_partitions`)
		if err != nil {
			return err
		}
		for _, t := range append(rollups, "top_remote") {
			alters = append(alters, `ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS estimated_rx DOUBLE DEFAULT 0`,
				`ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS estimated_tx DOUBLE DEFAULT 0`)
		}
		for _, q := range alters {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	},
	// 13-14: Internal Exporters and Data Sources are state.
	nothing, nothing,
	// 15: DNS Queries (v2), one table per UTC day like raw Flows (see dns.go).
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS dns_days (day DATE PRIMARY KEY, table_name VARCHAR NOT NULL UNIQUE)`),
	// 16: Devices (v2): raw Flows keep the MAC of their Local Host and Internal Peer,
	// Rollups the Local Host's.
	func(ctx context.Context, tx *sql.Tx) error {
		var alters []string
		days, err := duckfile.Strings(ctx, tx, `SELECT table_name FROM flow_days`)
		if err != nil {
			return err
		}
		for _, t := range days {
			alters = append(alters, `ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS local_mac VARCHAR DEFAULT ''`,
				`ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS peer_mac VARCHAR DEFAULT ''`)
		}
		rollups, err := duckfile.Strings(ctx, tx, `SELECT table_name FROM rollup_partitions`)
		if err != nil {
			return err
		}
		for _, t := range rollups {
			alters = append(alters, `ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS local_mac VARCHAR DEFAULT ''`)
		}
		for _, q := range alters {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	},
	// 17: raw Flows keep the name their Remote IP was looked up as (Domain Attribution).
	func(ctx context.Context, tx *sql.Tx) error {
		days, err := duckfile.Strings(ctx, tx, `SELECT table_name FROM flow_days`)
		if err != nil {
			return err
		}
		for _, t := range days {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE `+t+` ADD COLUMN IF NOT EXISTS domain VARCHAR DEFAULT ''`); err != nil {
				return fmt.Errorf("%s: %w", t, err)
			}
		}
		return nil
	},
	// 18: Domain Rollups (v2), listed like Rollup tables (see domainrollups.go).
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS domain_rollup_partitions (granularity VARCHAR NOT NULL, period DATE NOT NULL, table_name VARCHAR NOT NULL UNIQUE, PRIMARY KEY (granularity, period))`),
	// 19: Device merges are state.
	nothing,
	// 20: Interface Counters (v2.1): SNMP counters per minute and hour, listed like
	// Rollup tables (see ifcounters.go). The interfaces themselves are state.
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS iface_partitions (granularity VARCHAR NOT NULL, period DATE NOT NULL, table_name VARCHAR NOT NULL UNIQUE, PRIMARY KEY (granularity, period))`),
	// 21: Device Health (v2.1): SNMP devices' readings per minute and hour (see health.go).
	// Their boots, restarts and Wi-Fi registrations are state.
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS health_minute (bucket TIMESTAMP NOT NULL, source VARCHAR NOT NULL, metric VARCHAR NOT NULL,
				value DOUBLE NOT NULL, PRIMARY KEY (bucket, source, metric))`,
			`CREATE TABLE IF NOT EXISTS health_hour (bucket TIMESTAMP NOT NULL, source VARCHAR NOT NULL, metric VARCHAR NOT NULL,
				total DOUBLE NOT NULL, n UINTEGER NOT NULL, lo DOUBLE NOT NULL, hi DOUBLE NOT NULL, PRIMARY KEY (bucket, source, metric))`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 22-25: Neighbors, Device Software and the notification tables are state.
	nothing, nothing, nothing, nothing,
	// 26: First-seen: when each Device first did something, by dimension (see firstseen.go).
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS first_seen (mac VARCHAR NOT NULL, dimension VARCHAR NOT NULL, value VARCHAR NOT NULL,
		first_seen TIMESTAMP NOT NULL, last_seen TIMESTAMP NOT NULL, PRIMARY KEY (mac, dimension, value))`),
	// 27-29: Message Templates, Reports and Users as Recipients are state.
	nothing, nothing, nothing,
	// 30: progress markers (see markers.go). How far Domain Rollups are built was a setting
	// before the split; it moves here, so it stays with the tables it describes.
	func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS flowdata_markers (key VARCHAR PRIMARY KEY, value VARCHAR NOT NULL)`); err != nil {
			return err
		}
		var settings int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name = 'settings'`).Scan(&settings); err != nil || settings == 0 {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO flowdata_markers SELECT key, value FROM settings WHERE key = ? ON CONFLICT DO NOTHING`, keyDomainsBuilt)
		return err
	},
	// 31: DNS Names beside every DNS day (see dnsnames.go), built from its raw rows.
	func(ctx context.Context, tx *sql.Tx) error {
		days, err := duckfile.Strings(ctx, tx, `SELECT table_name FROM dns_days`)
		if err != nil {
			return err
		}
		for _, t := range days {
			if err := rebuildDNSNames(ctx, tx, t); err != nil {
				return err
			}
		}
		return nil
	},
}

// nothing is a migration that has no Flow Data half.
func nothing(context.Context, *sql.Tx) error { return nil }
