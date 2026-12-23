package clickhouse

import (
	"context"
	"fmt"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// DNS Names are how often each name was looked up per UTC day, and how often blocked, so the
// search (SearchDNSNames) never reads raw DNS Queries. A materialized view fills them from
// every insert into the DNS table. A day is a partition of the same day as the DNS one:
// DropDay drops both, and ReplaceDay, whose swap the view doesn't see, rebuilds the day.
// SummingMergeTree merges rows lazily, so reads sum them.
const (
	tblDNSNames   = "dns_names"
	tblDNSNamesMV = "dns_names_mv"
)

// dnsNamesSelect counts the DNS rows of table dns that where (or every row, when "")
// selects into DNS Names.
func dnsNamesSelect(dns, where string) string {
	q := `SELECT toDate(d.time) AS day, d.name AS name, d.registrable AS registrable, count() AS lookups, countIf(d.blocked) AS blocked
		FROM ` + dns + ` AS d`
	if where != "" {
		q += ` WHERE ` + where
	}
	return q + ` GROUP BY day, name, registrable`
}

// dnsNamesMigration makes DNS Names and fills them from the DNS rows stored so far. Every
// statement is safe to run again: the fill starts from an empty table.
func (s *Store) dnsNamesMigration() []string {
	dns, names := s.table(specByTable[flowdata.TableDNS]), s.qual(tblDNSNames)
	return []string{
		`CREATE TABLE IF NOT EXISTS ` + names + ` (day Date, name String, registrable String, lookups UInt64, blocked UInt64)
			ENGINE = SummingMergeTree PARTITION BY toYYYYMMDD(day) ORDER BY (day, name, registrable)`,
		`CREATE MATERIALIZED VIEW IF NOT EXISTS ` + s.qual(tblDNSNamesMV) + ` TO ` + names + ` AS ` + dnsNamesSelect(dns, ""),
		`TRUNCATE TABLE ` + names,
		`INSERT INTO ` + names + ` ` + dnsNamesSelect(dns, "") + ` SETTINGS max_partitions_per_insert_block = 0`,
	}
}

// rebuildDNSNames makes the DNS Names of partition id what the DNS rows of that day say.
func (s *Store) rebuildDNSNames(ctx context.Context, id string) error {
	if !partitionIDPattern.MatchString(id) {
		return fmt.Errorf("partition id %q is not a day", id)
	}
	if err := s.owned(); err != nil {
		return err
	}
	names := s.qual(tblDNSNames)
	err := s.long.Exec(ctx, chconn.Swap, `ALTER TABLE `+names+` DROP PARTITION ID '`+id+`'`)
	if err == nil {
		err = s.long.Exec(ctx, chconn.Build, `INSERT INTO `+names+` `+dnsNamesSelect(s.table(specByTable[flowdata.TableDNS]), `d._partition_id = '`+id+`'`))
	}
	if err != nil {
		return fmt.Errorf("rebuilding DNS Names of %s: %w", id, err)
	}
	return nil
}
