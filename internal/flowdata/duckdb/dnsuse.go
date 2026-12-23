package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// deviceAddresses lists the addresses macs used in the Rollup tables' [from, to).
func (s *Store) deviceAddresses(ctx context.Context, tables []string, from, to time.Time, macs []string) ([]string, error) {
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT DISTINCT local_host FROM %s WHERE bucket >= $1 AND bucket < $2 AND local_mac IN `+macList(macs), t)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT local_host FROM (`+strings.Join(parts, "\nUNION ALL\n")+`) ORDER BY 1`, from, to)
	if err != nil {
		return nil, fmt.Errorf("device addresses: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// DNSServers lists the DNS servers addrs sent to in [from, to), busiest first. Raw Flows
// only: older ranges have none.
func (s *Store) DNSServers(ctx context.Context, addrs []string, from, to time.Time) ([]flowdata.DNSServer, error) {
	out := []flowdata.DNSServer{}
	tables := s.tablesFor(from, to)
	if len(tables) == 0 || len(addrs) == 0 {
		return out, nil
	}
	a := &sqlArgs{}
	where := fmt.Sprintf(`end_ts >= %s AND start_ts < %s AND direction IN (2, 3) AND peer_port IN (53, 853) AND %s`,
		a.add(from.UTC()), a.add(to.UTC()), inList(a, "local_host", addrs))
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT peer, peer_port, bytes, end_ts FROM %s WHERE %s`, t, where)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT peer, peer_port, count(*), sum(bytes), max(end_ts) FROM (`+strings.Join(parts, " UNION ALL ")+`)
		GROUP BY peer, peer_port ORDER BY 3 DESC, 1 LIMIT 20`, a.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d flowdata.DNSServer
		if err := rows.Scan(&d.Server, &d.Port, &d.Flows, &d.Bytes, &d.Last); err != nil {
			return nil, err
		}
		d.Last = d.Last.UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}

// DNSUses lists which Local Hosts sent DNS (port 53, or 853 for DNS over TLS) to which
// servers in [from, to), with their Devices. Raw Flows only.
func (s *Store) DNSUses(ctx context.Context, from, to time.Time, devs flowdata.Devices) ([]flowdata.DNSUse, error) {
	tables := s.tablesFor(from, to)
	if len(tables) == 0 {
		return nil, nil
	}
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT local_mac, local_host, peer, peer_port, end_ts FROM %s WHERE end_ts >= $1 AND start_ts < $2 AND direction IN (2, 3) AND peer_port IN (53, 853) AND local_host IS NOT NULL`, t)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceExpr(devs, "u.local_mac")+`, u.local_host, u.peer, u.peer_port, count(*), max(u.end_ts)
		FROM (`+strings.Join(parts, " UNION ALL ")+`) u
		GROUP BY 1, 2, 3, 4 ORDER BY 1, 2, 3, 4`, from.UTC(), to.UTC())
	if err != nil {
		return nil, fmt.Errorf("dns uses: %w", err)
	}
	defer rows.Close()
	var out []flowdata.DNSUse
	for rows.Next() {
		var u flowdata.DNSUse
		var mac, host, server string
		if err := rows.Scan(&mac, &host, &server, &u.Port, &u.Flows, &u.Last); err != nil {
			return nil, err
		}
		if mac != "" {
			var ok bool
			if u.MAC, ok = parseMAC(mac); !ok {
				continue
			}
		}
		if u.Host, err = netip.ParseAddr(host); err != nil {
			continue
		}
		if u.Server, err = netip.ParseAddr(server); err != nil {
			continue
		}
		u.Host, u.Server, u.Last = u.Host.Unmap(), u.Server.Unmap(), u.Last.UTC()
		out = append(out, u)
	}
	return out, rows.Err()
}

func parseMAC(s string) (flow.MAC, bool) {
	m, err := flow.ParseMAC(s)
	return m, err == nil
}
