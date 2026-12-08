package duckdb

import (
	"sort"
	"strconv"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// devicesCTE defines router_macs(mac) and device_merges(mac, into_mac) for a query, from
// the Device state the caller passed in. MACs come from flow.MAC, so they hold only hex
// digits and colons and are written into the query as literals.
func devicesCTE(d flowdata.Devices) string {
	routers := make([]string, 0, len(d.Routers))
	for _, m := range d.Routers {
		routers = append(routers, `('`+m.String()+`')`)
	}
	sort.Strings(routers)
	merges := make([]string, 0, len(d.Merged))
	for m, into := range d.Merged {
		merges = append(merges, `('`+m.String()+`', '`+into.String()+`')`)
	}
	sort.Strings(merges)
	r := `router_macs(mac) AS (SELECT ''::VARCHAR WHERE false)`
	if len(routers) > 0 {
		r = `router_macs(mac) AS (VALUES ` + strings.Join(routers, ", ") + `)`
	}
	m := `device_merges(mac, into_mac) AS (SELECT ''::VARCHAR, ''::VARCHAR WHERE false)`
	if len(merges) > 0 {
		m = `device_merges(mac, into_mac) AS (VALUES ` + strings.Join(merges, ", ") + `)`
	}
	return r + ", " + m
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
