package duckdb

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The Device state a query counts by (flowdata.Devices) is written into the query as
// expressions over the MAC column, not joined: MACs come from flow.MAC, so they hold only
// hex digits and colons and are safe as literals.

// mergedExpr is the MAC col counts as: its merge target, or itself.
func mergedExpr(d flowdata.Devices, col string) string {
	if len(d.Merged) == 0 {
		return col
	}
	cases := make([]string, 0, len(d.Merged))
	for m, into := range d.Merged {
		cases = append(cases, `WHEN '`+m.String()+`' THEN '`+into.String()+`'`)
	}
	sort.Strings(cases)
	return `CASE ` + col + ` ` + strings.Join(cases, " ") + ` ELSE ` + col + ` END`
}

// deviceExpr is the Device col's MAC counts as: merged into its target, and none (an empty
// string) for no MAC or a router hop.
func deviceExpr(d flowdata.Devices, col string) string {
	notRouter := `true`
	if len(d.Routers) > 0 {
		list := make([]string, len(d.Routers))
		for i, m := range d.Routers {
			list[i] = `'` + m.String() + `'`
		}
		sort.Strings(list)
		notRouter = col + ` NOT IN (` + strings.Join(list, ", ") + `)`
	}
	return `CASE WHEN ` + col + ` <> '' AND ` + notRouter + ` THEN ` + mergedExpr(d, col) + ` ELSE '' END`
}

// deviceWhere is the condition that keeps the rows that count as a Device's: mac and host are
// the columns of a Local Host's MAC and address. The first half lets the scan skip the rows of
// other Devices.
func deviceWhere(a *sqlArgs, d *flowdata.DeviceTraffic, mac, host string) string {
	return fmt.Sprintf(`(%[1]s IN %[2]s AND (%[1]s IN %[3]s OR %[4]s))`,
		mac, macList(d.Candidates()), macList(d.MACs), inList(a, host, d.Sole))
}

// macList is MACs as a SQL list of literals, or a list that matches nothing.
func macList(macs []string) string {
	if len(macs) == 0 {
		return `('')`
	}
	out := make([]string, len(macs))
	for i, m := range macs {
		out[i] = `'` + strings.ReplaceAll(m, `'`, ``) + `'`
	}
	return `(` + strings.Join(out, ", ") + `)`
}

// indexList is interface numbers as a SQL list, or a list that matches nothing.
func indexList(ix []uint32) string {
	if len(ix) == 0 {
		return `(NULL)`
	}
	out := make([]string, len(ix))
	for i, n := range ix {
		out[i] = strconv.FormatUint(uint64(n), 10)
	}
	return `(` + strings.Join(out, ", ") + `)`
}
