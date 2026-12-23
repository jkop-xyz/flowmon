package clickhouse

import (
	"context"
	"fmt"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// systemTables are the system tables Flowmon reads that need a right of their own, as they
// do on a server with the default settings, and the columns it reads: what a day holds, which
// deletes wait (KILL MUTATION reads these too) and which statements still run. Every user can
// read system.databases and system.tables. docs/clickhouse.md grants the same tables.
var systemTables = []struct{ name, columns string }{
	{"parts", "database, table, partition, active, rows, bytes_on_disk"},
	{"mutations", "database, table, mutation_id, command, is_done"},
	{"processes", "query, query_kind, query_id"},
}

// missingGrants lists the statements that give user the rights on system tables it lacks.
func missingGrants(ctx context.Context, conn driver.Conn, user string) ([]string, error) {
	var out []string
	for _, t := range systemTables {
		err := conn.Exec(ctx, "SELECT "+t.columns+" FROM system."+t.name+" LIMIT 0")
		switch {
		case isCode(err, codeAccessDenied):
			out = append(out, "GRANT SELECT ON system."+t.name+" TO "+quoteUser(user))
		case err != nil:
			return nil, err
		}
	}
	return out, nil
}

func quoteUser(user string) string {
	if identifier.MatchString(user) {
		return user
	}
	return "`" + strings.NewReplacer("\\", "\\\\", "`", "\\`").Replace(user) + "`"
}

func grantMessage(user string, grants []string) string {
	return fmt.Sprintf("The user %q can't read system tables that Flowmon needs. As a ClickHouse administrator, run: %s. For a user set up in users.xml, add it to the user's <grants> instead.",
		user, strings.Join(grants, "; "))
}

// CheckRights fails when user can't read the system tables Flowmon needs, with the GRANT to
// run in the error. An Open calls it first: without them a store could not tell whether a
// statement of an earlier run still removes what it is about to write. label prefixes the
// error, such as "log store".
func CheckRights(ctx context.Context, conn driver.Conn, user, label string) error {
	grants, err := missingGrants(ctx, conn, user)
	if err != nil {
		return fmt.Errorf("%s: checking the rights on system tables: %w", label, err)
	}
	if len(grants) > 0 {
		return fmt.Errorf("%s: %s", label, grantMessage(user, grants))
	}
	return nil
}
