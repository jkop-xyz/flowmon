package clickhouse

import (
	"context"
	"fmt"
)

// Migrate applies the numbered migrations of a store that its table (qualified, created
// if missing) has not recorded yet. It refuses a schema newer than the migrations it
// knows, so an older Flowmon never writes to a database a newer one has changed.
//
// Every statement of a migration must be safe to run again: the version is recorded after
// the statements, so a crash between the two makes the next call run them a second time.
// Use CREATE TABLE IF NOT EXISTS, ADD COLUMN IF NOT EXISTS and the like. Never edit an
// applied migration; add a new one.
//
// A migration that fills a table takes as long as the store is big, so conn is a Patient.
func Migrate(ctx context.Context, conn *Patient, table, label string, migrations [][]string) error {
	if err := conn.Exec(ctx, Migration, `CREATE TABLE IF NOT EXISTS `+table+
		` (version UInt32, applied_at DateTime64(6, 'UTC')) ENGINE = MergeTree ORDER BY version`); err != nil {
		return fmt.Errorf("%s migrations: %w", label, err)
	}
	var current uint32
	if err := conn.QueryRow(ctx, Migration, `SELECT max(version) FROM `+table).Scan(&current); err != nil {
		return fmt.Errorf("%s migrations: %w", label, err)
	}
	if int(current) > len(migrations) {
		return fmt.Errorf("%s is at schema version %d, newer than this Flowmon (%d); upgrade Flowmon", label, current, len(migrations))
	}
	for v := int(current) + 1; v <= len(migrations); v++ {
		for _, stmt := range migrations[v-1] {
			if err := conn.Exec(ctx, Migration, stmt); err != nil {
				return fmt.Errorf("%s migration %d: %w", label, v, err)
			}
		}
		if err := conn.Exec(ctx, Migration, `INSERT INTO `+table+` (version, applied_at) VALUES (?, now64(6, 'UTC'))`, uint32(v)); err != nil {
			return fmt.Errorf("%s migration %d: %w", label, v, err)
		}
	}
	return nil
}
