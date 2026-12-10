package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// Usage now answers "who is using the internet right now?" for the Overview: the
// Devices and domains behind the last few minutes of traffic with Remote IPs. It reads
// raw Flows, which carry their domain as soon as they are stored, because Domain
// Rollups run a few minutes behind.

// UsageNow ranks the Devices and domains by their traffic with Remote IPs in [from, to),
// as average bits per second, limit of each. A router hop's MAC counts as none, and a
// merged MAC as its Device. Traffic without a MAC counts by address, merged into
// groups (Host Labels' prefixes) as in Top.
func (s *Store) UsageNow(ctx context.Context, from, to time.Time, groups []netip.Prefix, limit int, state flowdata.Devices) (flowdata.NowResult, error) {
	res, err := flowdata.NewNow(from, to)
	if err != nil {
		return res, err
	}
	tables := s.tablesFor(from, to)
	if len(tables) == 0 {
		return res, nil
	}
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT local_host, local_mac, domain, direction, bytes FROM %s WHERE end_ts >= $1 AND end_ts < $2 AND direction IN (1, 2)`, t)
	}
	rows, err := s.db.QueryContext(ctx, `
WITH r AS (`+strings.Join(parts, "\nUNION ALL\n")+`)
SELECT coalesce(r.local_host, ''), `+deviceExpr(state, "r.local_mac")+`, r.domain, r.direction, sum(r.bytes)
FROM r GROUP BY 1, 2, 3, 4`, from.UTC(), to.UTC())
	if err != nil {
		return res, fmt.Errorf("usage now: %w", err)
	}
	defer rows.Close()
	var sums []flowdata.NowSum
	for rows.Next() {
		var n flowdata.NowSum
		if err := rows.Scan(&n.Host, &n.MAC, &n.Domain, &n.Dir, &n.Bytes); err != nil {
			return res, err
		}
		sums = append(sums, n)
	}
	if err := rows.Err(); err != nil {
		return res, err
	}
	res.Rank(sums, groups, limit)
	return res, nil
}
