package duckdb

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// estimateColumns turns a sum over Rollup byte columns into the same sum over their
// estimated parts.
var estimateColumns = strings.NewReplacer("bytes_rx", "estimated_rx", "bytes_tx", "estimated_tx")

// Top ranks Local Hosts, protocols, Service Ports, countries or ASN Owners by bytes, and
// orders equal totals by the value ranked (columns 1, 3, 4, 5 and 6 of g: host, protocol,
// Service Port, country, ASN), so a Limit keeps the same ones every time. Ranges of a day
// or more are answered from hour Rollups, shorter ones from minute Rollups.
func (s *Store) Top(ctx context.Context, q flowdata.TopQuery) (flowdata.TopResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.TopResult{}, flowdata.ErrInvalidRange
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, flowdata.MaxTopLimit)
	if q.Dimension == flowdata.TopRemoteIPs {
		r, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: q.From, To: q.To, Exporter: q.Exporter, Limit: q.Limit})
		if err != nil {
			return flowdata.TopResult{}, err
		}
		res := flowdata.TopResult{From: r.From, To: r.To, Source: r.Source, Items: []flowdata.TopItem{}, TotalBytes: r.TotalBytes,
			EstimatedBytes: r.EstimatedBytes, Approximate: r.Approximate, Count: r.Count}
		for _, it := range r.Items {
			res.Items = append(res.Items, flowdata.TopItem{RemoteIP: it.RemoteIP, Country: it.Country, ASN: it.ASN, ASNOrg: it.ASNOrg,
				ReceivedBytes: it.ReceivedBytes, SentBytes: it.SentBytes, TotalBytes: it.TotalBytes, Flows: it.Flows,
				EstimatedBytes: it.EstimatedBytes})
		}
		return res, nil
	}
	g, source := flowdata.Minute, flowdata.SourceMinute
	if q.To.Sub(q.From) >= 24*time.Hour {
		g, source = flowdata.Hour, flowdata.SourceHour
	}
	from, to := q.From.UTC().Truncate(g.Bucket()), q.To.UTC()
	res := flowdata.TopResult{From: from, To: to, Source: source, Items: []flowdata.TopItem{}}
	if q.Dimension == flowdata.TopDevices {
		return s.topDevices(ctx, q, g, res, q.Devices)
	}

	var group, selectKey, filter string
	received := `sum(CASE WHEN peer_kind = 1 THEN bytes_rx ELSE 0 END)`
	sent := `sum(CASE WHEN peer_kind = 1 THEN bytes_tx ELSE 0 END)`
	internal := `sum(CASE WHEN peer_kind = 2 THEN bytes_tx ELSE 0 END)`
	switch q.Dimension {
	case flowdata.TopLocalHosts:
		group, selectKey = `local_host`, `local_host, bool_or(local_is_exporter_host), 0::UTINYINT, 0::USMALLINT, '', 0::UINTEGER`
		received, sent, internal = `sum(bytes_rx)`, `sum(bytes_tx)`, `0::DOUBLE`
	case flowdata.TopProtocols:
		group, selectKey = `protocol`, `'', false, protocol, 0::USMALLINT, '', 0::UINTEGER`
	case flowdata.TopServicePorts:
		group, selectKey = `protocol, service_port`, `'', false, protocol, service_port, '', 0::UINTEGER`
	case flowdata.TopCountries:
		group, selectKey, filter = `peer_country`, `'', false, 0::UTINYINT, 0::USMALLINT, peer_country, 0::UINTEGER`, ` AND peer_kind = 1`
		received, sent, internal = `sum(bytes_rx)`, `sum(bytes_tx)`, `0::DOUBLE`
	case flowdata.TopASNs:
		group, selectKey, filter = `peer_asn`, `'', false, 0::UTINYINT, 0::USMALLINT, '', peer_asn`, ` AND peer_kind = 1`
		received, sent, internal = `sum(bytes_rx)`, `sum(bytes_tx)`, `0::DOUBLE`
	default:
		return flowdata.TopResult{}, flowdata.ErrUnknownDimension
	}

	tables := s.rollupTablesFor(g, from, to)
	if len(tables) == 0 {
		return res, nil
	}
	if q.Internet {
		filter = ` AND peer_kind = 1`
	}
	where := `bucket >= $1 AND bucket < $2` + filter
	args := []any{from, to}
	if q.Exporter.IsValid() {
		where += ` AND exporter = $3`
		args = append(args, q.Exporter.String())
	}
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf(`SELECT * FROM %s WHERE %s`, t, where))
	}
	union := strings.Join(parts, "\nUNION ALL\n")
	// Host groups are merged below, so every Local Host is read.
	grouping := q.Dimension == flowdata.TopLocalHosts && len(q.HostGroups) > 0
	limit := fmt.Sprintf("LIMIT %d", q.Limit)
	if grouping {
		limit = ""
	}

	// The estimated part of the total counts the same bytes, from the estimate columns.
	estimated := estimateColumns.Replace(received + " + " + sent + " + " + internal)
	query := fmt.Sprintf(`
WITH r AS (%[1]s),
g AS (SELECT %[2]s, %[3]s AS rx, %[4]s AS tx, %[5]s AS internal, %[8]s AS est FROM r GROUP BY %[6]s)
SELECT *, rx + tx + internal AS total, sum(rx + tx + internal) OVER () AS grand_total, sum(est) OVER () AS grand_est,
	count(*) OVER () AS n
FROM g ORDER BY total DESC, 1, 3, 4, 5, 6 %[7]s`, union, selectKey, received, sent, internal, group, limit, estimated)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return flowdata.TopResult{}, fmt.Errorf("top %s query: %w", q.Dimension, err)
	}
	defer rows.Close()
	for rows.Next() {
		var it flowdata.TopItem
		if err := rows.Scan(&it.Host, &it.LocalIsExporterHost, &it.Protocol, &it.ServicePort, &it.Country, &it.ASN,
			&it.ReceivedBytes, &it.SentBytes, &it.InternalBytes, &it.EstimatedBytes, &it.TotalBytes, &res.TotalBytes, &res.EstimatedBytes, &res.Count); err != nil {
			return flowdata.TopResult{}, err
		}
		if it.ASN != 0 {
			it.ASNOrg = s.ASNName(it.ASN)
		}
		res.Items = append(res.Items, it)
	}
	if err := rows.Err(); err != nil {
		return flowdata.TopResult{}, err
	}
	if grouping {
		all := groupTopHosts(res.Items, q.HostGroups, math.MaxInt)
		res.Count = len(all)
		res.Items = all[:min(q.Limit, len(all))]
	}
	return res, nil
}
