// Package flowstore is the Flow Store's settings and state (ADR 0001): Exporter
// decisions, Data Sources, settings, Devices and their addresses, Host Labels, interfaces,
// neighbors, notification Rules, Channels, Events and Reports. They are small, updated in
// place, and needed by collection even when an external database is down, so they live in
// the local DuckDB file whichever engine holds the bulk Flow Data (internal/flowdata).
// It is reached only through named methods, never through ad-hoc SQL from callers.
package flowstore

import (
	"context"
	"database/sql"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
)

// stateTable is the migration table of this package's track. It is the table the Flow
// Store had before it was split, so a file from before the split needs no migration.
const stateTable = "flowmon_migrations"

// Store is safe for concurrent use.
type Store struct {
	file *duckfile.File
	db   *sql.DB
}

// New applies pending state migrations to f and returns the store on it. The caller
// closes f.
func New(ctx context.Context, f *duckfile.File) (*Store, error) {
	if err := f.Migrate(ctx, "flow store", stateTable, 0, migrations); err != nil {
		return nil, err
	}
	return &Store{file: f, db: f.DB()}, nil
}

// SchemaVersion returns the applied schema version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	return s.file.Version(ctx, stateTable)
}

func nothing(context.Context, *sql.Tx) error { return nil }

// migrations are applied in order and recorded in flowmon_migrations. Never edit an
// applied migration; add a new one.
//
// The first 29 are the state halves of the migrations the Flow Store had before it was
// split into state and Flow Data (internal/flowdata/duckdb keeps the other halves, with
// the same numbers).
var migrations = []duckfile.Migration{
	// 1-2: catalogues of day and Rollup tables are Flow Data.
	nothing, nothing,
	// 3: approved and ignored Exporters. Kept here, not in the App Store, because
	// collection needs them even when the App Store is unreachable (ADR 0001).
	duckfile.Stmt(`CREATE TABLE exporters (
		address VARCHAR PRIMARY KEY,
		status VARCHAR NOT NULL,
		role VARCHAR NOT NULL,
		classification_mode VARCHAR NOT NULL,
		name VARCHAR NOT NULL,
		decided_at TIMESTAMP NOT NULL,
		decided_by VARCHAR NOT NULL
	)`),
	// 4: interface number → name per Exporter, with the time range each mapping was valid,
	// so reprocessing uses the mapping that applied when a Flow happened (ADR 0003/0004).
	duckfile.Stmt(`CREATE TABLE interface_mappings (
		exporter VARCHAR NOT NULL,
		if_index UINTEGER NOT NULL,
		name VARCHAR NOT NULL,
		source VARCHAR NOT NULL,
		valid_from TIMESTAMP NOT NULL,
		valid_to TIMESTAMP
	)`),
	// 5: Interface Roles, by interface name.
	duckfile.Stmt(`CREATE TABLE interface_roles (exporter VARCHAR NOT NULL, name VARCHAR NOT NULL, role VARCHAR NOT NULL, PRIMARY KEY (exporter, name))`),
	// 6: when an Exporter's classification changed, for chart markers.
	duckfile.Stmt(`CREATE TABLE classification_changes (exporter VARCHAR NOT NULL, changed_at TIMESTAMP NOT NULL, description VARCHAR NOT NULL)`),
	// 7: SNMP settings per Exporter, as JSON with secrets encrypted.
	duckfile.Stmt(`CREATE TABLE snmp_configs (exporter VARCHAR PRIMARY KEY, config VARCHAR NOT NULL)`),
	// 8-10: SNMP deltas per hour, ASN names and Top Remote IPs are Flow Data.
	nothing, nothing, nothing,
	// 11: collection settings set in the UI (Local Networks, retention). Kept here, not in
	// the App Store, so collection never depends on the App Store (ADR 0001).
	duckfile.Stmt(`CREATE TABLE settings (key VARCHAR PRIMARY KEY, value VARCHAR NOT NULL)`),
	// 12: Exporters can have a Sampling Rate set by hand.
	duckfile.Stmt(`ALTER TABLE exporters ADD COLUMN IF NOT EXISTS sampling_rate UINTEGER DEFAULT 0`),
	// 13: Internal Exporters: their LAN subnets, and whether an Exporter sees the same
	// traffic at several points (so duplicates are removed).
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`ALTER TABLE exporters ADD COLUMN IF NOT EXISTS subnets VARCHAR DEFAULT ''`,
			`ALTER TABLE exporters ADD COLUMN IF NOT EXISTS multiple_points BOOLEAN DEFAULT false`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 14: Data Sources (v2): integrations other than Exporters, such as AdGuard Home.
	// settings is a JSON object whose secret fields are sealed with secret.key.
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS data_sources (id VARCHAR PRIMARY KEY, kind VARCHAR NOT NULL, name VARCHAR NOT NULL, enabled BOOLEAN NOT NULL, settings VARCHAR NOT NULL, created TIMESTAMP NOT NULL)`),
	// 15: the DNS Queries catalogue is Flow Data.
	nothing,
	// 16: Devices (v2): the addresses each MAC used, and the MACs that are router hops
	// (see devices.go).
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS device_addresses (mac VARCHAR NOT NULL, address VARCHAR NOT NULL, first_seen TIMESTAMP NOT NULL, last_seen TIMESTAMP NOT NULL, PRIMARY KEY (mac, address))`,
			`CREATE TABLE IF NOT EXISTS router_macs (mac VARCHAR PRIMARY KEY, exporter VARCHAR NOT NULL, reason VARCHAR NOT NULL, since TIMESTAMP NOT NULL)`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 17-18: Domain Attribution columns and the Domain Rollups catalogue are Flow Data.
	nothing, nothing,
	// 19: Device merges (v2): a MAC counted as another Device (Private Addresses). Kept
	// flat: into_mac is never itself merged.
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS device_merges (mac VARCHAR PRIMARY KEY, into_mac VARCHAR NOT NULL, reason VARCHAR NOT NULL, merged_at TIMESTAMP NOT NULL)`),
	// 20: SNMP interfaces (v2.1). Their counters are Flow Data.
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS snmp_interfaces (source VARCHAR NOT NULL, if_index UINTEGER NOT NULL, name VARCHAR NOT NULL, alias VARCHAR NOT NULL,
		speed UBIGINT NOT NULL, up BOOLEAN NOT NULL, last_seen TIMESTAMP NOT NULL, PRIMARY KEY (source, if_index))`),
	// 21: Device Health (v2.1): SNMP devices' boots and restarts, and their Wi-Fi
	// registrations now (see health.go). Their readings are Flow Data.
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS snmp_boots (source VARCHAR PRIMARY KEY, boot_at TIMESTAMP NOT NULL)`,
			`CREATE TABLE IF NOT EXISTS snmp_restarts (source VARCHAR NOT NULL, restarted_at TIMESTAMP NOT NULL, PRIMARY KEY (source, restarted_at))`,
			`CREATE TABLE IF NOT EXISTS snmp_wifi_clients (source VARCHAR NOT NULL, mac VARCHAR NOT NULL, if_index UINTEGER NOT NULL,
				signal INTEGER NOT NULL, tx_rate UBIGINT NOT NULL, rx_rate UBIGINT NOT NULL, connected_seconds DOUBLE NOT NULL,
				seen TIMESTAMP NOT NULL, PRIMARY KEY (source, mac, if_index))`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 22: Neighbors (v2.1): the address-to-MAC mappings in SNMP sources' neighbor tables,
	// where each was seen (see neighbors.go).
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS neighbors (source VARCHAR NOT NULL, mac VARCHAR NOT NULL, address VARCHAR NOT NULL,
		if_index UINTEGER NOT NULL, first_seen TIMESTAMP NOT NULL, last_seen TIMESTAMP NOT NULL, PRIMARY KEY (source, mac, address))`),
	// 23: Device Software (v2.4): what each SNMP device last said it runs (see health.go).
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS snmp_software (source VARCHAR PRIMARY KEY, version VARCHAR NOT NULL, board VARCHAR NOT NULL,
		firmware VARCHAR NOT NULL, firmware_upgrade VARCHAR NOT NULL, seen TIMESTAMP NOT NULL)`),
	// 24: Notification Channels (see notificationchannels.go). settings is a JSON object;
	// secrets is a JSON object whose values are sealed with secret.key.
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS notification_channels (id VARCHAR PRIMARY KEY, kind VARCHAR NOT NULL, name VARCHAR NOT NULL,
		enabled BOOLEAN NOT NULL, settings VARCHAR NOT NULL, secrets VARCHAR NOT NULL, created TIMESTAMP NOT NULL, updated TIMESTAMP NOT NULL)`),
	// 25: Notification Rules, Events, deliveries and mutes, and what the detectors last
	// saw (see notificationevents.go, ADR 0006).
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS notification_rules (id VARCHAR PRIMARY KEY, template VARCHAR NOT NULL, params VARCHAR NOT NULL,
				recipients VARCHAR NOT NULL, cooldown_seconds BIGINT NOT NULL, enabled BOOLEAN NOT NULL, builtin BOOLEAN NOT NULL,
				created TIMESTAMP NOT NULL, updated TIMESTAMP NOT NULL)`,
			`CREATE TABLE IF NOT EXISTS notification_events (id VARCHAR PRIMARY KEY, occurred TIMESTAMP NOT NULL, rule VARCHAR NOT NULL,
				kind VARCHAR NOT NULL, subject VARCHAR NOT NULL, title VARCHAR NOT NULL, body VARCHAR NOT NULL, link VARCHAR NOT NULL,
				payload VARCHAR NOT NULL, counted BOOLEAN NOT NULL)`,
			`CREATE TABLE IF NOT EXISTS notification_deliveries (event VARCHAR NOT NULL, channel VARCHAR NOT NULL, state VARCHAR NOT NULL,
				attempts INTEGER NOT NULL, next_attempt TIMESTAMP, sent_at TIMESTAMP, error VARCHAR NOT NULL, reason VARCHAR NOT NULL,
				batch VARCHAR NOT NULL, PRIMARY KEY (event, channel))`,
			`CREATE TABLE IF NOT EXISTS notification_mutes (subject VARCHAR PRIMARY KEY, expires TIMESTAMP, created TIMESTAMP NOT NULL, muted_by VARCHAR NOT NULL)`,
			`CREATE TABLE IF NOT EXISTS notification_state (key VARCHAR PRIMARY KEY, value VARCHAR NOT NULL)`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 26: the first-seen table is Flow Data.
	nothing,
	// 27: Message Templates: a Rule's own titles and bodies, and a note on an Event whose
	// message fell back to the built-in one (see notificationevents.go).
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`ALTER TABLE notification_rules ADD COLUMN IF NOT EXISTS messages VARCHAR DEFAULT '{}'`,
			`ALTER TABLE notification_events ADD COLUMN IF NOT EXISTS note VARCHAR DEFAULT ''`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 28: Reports: scheduled summaries (see notificationreports.go).
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS notification_reports (id VARCHAR PRIMARY KEY, name VARCHAR NOT NULL, enabled BOOLEAN NOT NULL,
		frequency VARCHAR NOT NULL, weekday INTEGER NOT NULL, at_minute INTEGER NOT NULL, sections VARCHAR NOT NULL,
		recipients VARCHAR NOT NULL, title VARCHAR NOT NULL, intro VARCHAR NOT NULL, created TIMESTAMP NOT NULL, updated TIMESTAMP NOT NULL)`),
	// 29: Users as Recipients (see notificationusers.go): a copy of each user's delivery
	// addresses, the owner of a personal Channel, and the user a delivery is for. The
	// deliveries table is rebuilt because its key gains user_id.
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS notification_users (id VARCHAR PRIMARY KEY, username VARCHAR NOT NULL, email VARCHAR NOT NULL,
				disabled BOOLEAN NOT NULL, use_email BOOLEAN NOT NULL, muted_rules VARCHAR NOT NULL, updated TIMESTAMP NOT NULL)`,
			`ALTER TABLE notification_channels ADD COLUMN IF NOT EXISTS owner VARCHAR DEFAULT ''`,
			`CREATE TABLE notification_deliveries_new (event VARCHAR NOT NULL, channel VARCHAR NOT NULL, user_id VARCHAR NOT NULL DEFAULT '',
				state VARCHAR NOT NULL, attempts INTEGER NOT NULL, next_attempt TIMESTAMP, sent_at TIMESTAMP, error VARCHAR NOT NULL,
				reason VARCHAR NOT NULL, batch VARCHAR NOT NULL, PRIMARY KEY (event, channel, user_id))`,
			`INSERT INTO notification_deliveries_new SELECT event, channel, '', state, attempts, next_attempt, sent_at, error, reason, batch FROM notification_deliveries`,
			`DROP TABLE notification_deliveries`,
			`ALTER TABLE notification_deliveries_new RENAME TO notification_deliveries`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 30: whether a user may read logs, so a message with log lines isn't sent to one who may not
	// (see notificationusers.go). Its number is the one epic/logs shipped it with.
	duckfile.Stmt(`ALTER TABLE notification_users ADD COLUMN IF NOT EXISTS reads_logs BOOLEAN DEFAULT false`),
	// 31: Flow Data moved how far Domain Rollups are built out of settings (its migration
	// 30). Nothing changes here; the version is recorded so a Flowmon from before the
	// split, which would count Domain Rollups from the stale setting, refuses the file as
	// newer than itself.
	nothing,
	// 32: connections to external storage engines (ClickHouse, ADR 0010). Settings is a
	// JSON object whose secret fields are sealed with secret.key. Kept in state, in the
	// local file, so they are known at start before anything connects.
	//
	// 31 and 32 were 30 and 31 before reads_logs took 30. A development file from then
	// recorded 30 without adding reads_logs and runs only this one, so it adds the column
	// too. Every statement here is idempotent.
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS storage_connections (id VARCHAR PRIMARY KEY, name VARCHAR NOT NULL, engine VARCHAR NOT NULL,
		settings VARCHAR NOT NULL, created TIMESTAMP NOT NULL)`,
			`ALTER TABLE notification_users ADD COLUMN IF NOT EXISTS reads_logs BOOLEAN DEFAULT false`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 33: where each store is moving between storage engines (ADR 0010, #225): which
	// engine serves it, the engine it is moving to, whether the move is paused, which
	// engine holds the old copy awaiting deletion, and the days already copied, so a move
	// resumes after a restart. Every statement is idempotent.
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS store_moves (store VARCHAR PRIMARY KEY, active VARCHAR NOT NULL, target VARCHAR NOT NULL,
		paused BOOLEAN NOT NULL, old VARCHAR NOT NULL, started TIMESTAMP, switched TIMESTAMP)`,
			`CREATE TABLE IF NOT EXISTS store_move_days (store VARCHAR NOT NULL, day DATE NOT NULL, records BIGINT NOT NULL, PRIMARY KEY (store, day))`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
	// 34: Interface Roles of Interfaces that have no name yet, by interface number, so a
	// role can be set before a name exists (#310). Roles by name stay in interface_roles
	// untouched; a role moves there when its Interface gets a name.
	duckfile.Stmt(`CREATE TABLE IF NOT EXISTS interface_index_roles (exporter VARCHAR NOT NULL, if_index UINTEGER NOT NULL, role VARCHAR NOT NULL, PRIMARY KEY (exporter, if_index))`),
	// 35: the diagnosis of a stored error, as JSON {code, params}, beside its text: a delivery's
	// last error, and the error a Data Source failing Event reports (#348). '' for none, and
	// for rows from before, which are classified from their text.
	func(ctx context.Context, tx *sql.Tx) error {
		for _, q := range []string{
			`ALTER TABLE notification_deliveries ADD COLUMN IF NOT EXISTS diagnosis VARCHAR DEFAULT ''`,
			`ALTER TABLE notification_events ADD COLUMN IF NOT EXISTS diagnosis VARCHAR DEFAULT ''`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	},
}
