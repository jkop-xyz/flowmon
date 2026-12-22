package duckdb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// DNS Names are how often each name was looked up per UTC day, and how often blocked, so the
// search (SearchDNSNames) never reads raw DNS Queries. Each DNS day table has one beside it,
// with the same day: it is made and dropped with the day and rebuilt from the day's raw
// rows when the day is imported or replaced, so it follows DNS retention and storage moves
// without being a flowdata.Table of its own.

// dnsNamesTable names the DNS Names table of the UTC day of t. It must not start with
// "dns_", which names raw DNS days.
func dnsNamesTable(t time.Time) string { return "dnsnames_" + t.UTC().Format("20060102") }

// dnsNamesOf names the DNS Names table beside a raw DNS day table.
func dnsNamesOf(dnsDayTable string) string {
	day, _ := dnsDay(dnsDayTable)
	return dnsNamesTable(day)
}

const dnsNamesColumns = `(
	name VARCHAR NOT NULL,
	registrable VARCHAR NOT NULL,
	lookups UBIGINT NOT NULL,
	blocked UBIGINT NOT NULL,
	PRIMARY KEY (name, registrable)
)`

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// rebuildDNSNames makes the DNS Names of raw DNS day table raw exactly what its rows say.
func rebuildDNSNames(ctx context.Context, ex execer, raw string) error {
	names := dnsNamesOf(raw)
	for _, q := range []string{
		`DROP TABLE IF EXISTS ` + names,
		`CREATE TABLE ` + names + ` ` + dnsNamesColumns,
		`INSERT INTO ` + names + ` SELECT name, registrable, count(*), count(*) FILTER (WHERE blocked)
			FROM ` + raw + ` GROUP BY ALL`,
	} {
		if _, err := ex.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("building %s: %w", names, err)
		}
	}
	return nil
}

type dnsNameKey struct{ name, registrable string }

type dnsNameCount struct{ lookups, blocked uint64 }

// dnsNamesBatch bounds the rows of one statement that adds to DNS Names.
const dnsNamesBatch = 500

// addDNSNames adds qs, all of the day of raw DNS day table raw, to its DNS Names.
func addDNSNames(ctx context.Context, ex execer, raw string, qs []*flowdata.DNSQuery) error {
	counts := map[dnsNameKey]*dnsNameCount{}
	var keys []dnsNameKey
	for _, q := range qs {
		k := dnsNameKey{q.Name, q.Registrable}
		c := counts[k]
		if c == nil {
			c = &dnsNameCount{}
			counts[k] = c
			keys = append(keys, k)
		}
		c.lookups++
		if q.Blocked {
			c.blocked++
		}
	}
	names := dnsNamesOf(raw)
	for len(keys) > 0 {
		chunk := keys[:min(len(keys), dnsNamesBatch)]
		keys = keys[len(chunk):]
		args := make([]any, 0, 4*len(chunk))
		for _, k := range chunk {
			args = append(args, k.name, k.registrable, counts[k].lookups, counts[k].blocked)
		}
		insert := `INSERT INTO ` + names + ` VALUES (?, ?, ?, ?)` + strings.Repeat(`, (?, ?, ?, ?)`, len(chunk)-1) + `
			ON CONFLICT (name, registrable) DO UPDATE SET lookups = ` + names + `.lookups + excluded.lookups, blocked = ` + names + `.blocked + excluded.blocked`
		if _, err := ex.ExecContext(ctx, insert, args...); err != nil {
			return fmt.Errorf("counting into %s: %w", names, err)
		}
	}
	return nil
}
