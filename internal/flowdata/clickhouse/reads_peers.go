package clickhouse

import (
	"context"
	"fmt"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// servicePortOf mirrors flow.ServicePort over the port columns a and b.
func servicePortOf(a, b string) string {
	return fmt.Sprintf(`multiIf(%[1]s = 0, %[2]s, %[2]s = 0, %[1]s,
	%[1]s <= 1023 AND %[2]s > 1023, %[1]s, %[2]s <= 1023 AND %[1]s > 1023, %[2]s,
	least(%[1]s, %[2]s))`, a, b)
}

// servicePortSQL is the Service Port of a Flow with a Local Host.
var servicePortSQL = servicePortOf("local_port", "peer_port")

// HostPeers lists a Local Host's or Device's Peers per service from raw Flows.
func (s *Store) HostPeers(ctx context.Context, q flowdata.PeersQuery) (flowdata.PeersResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.PeersResult{}, flowdata.ErrInvalidRange
	}
	from, to := q.From.UTC(), q.To.UTC()
	res := flowdata.PeersResult{From: from, To: to, Items: []flowdata.PeerRow{}}
	days, err := s.Days(ctx, flowdata.TableFlows)
	if err != nil {
		return flowdata.PeersResult{}, err
	}
	var firstRaw time.Time
	if len(days) > 0 {
		firstRaw = days[0]
	}
	reason, err := flowdata.PeersReason(ctx, from, to, firstRaw, s.OldestRollup)
	if err != nil {
		return flowdata.PeersResult{}, err
	}
	if reason != "" {
		res.Reason = reason
		return res, nil
	}
	res.Exact = true
	limit := q.Limit
	if limit <= 0 || limit > flowdata.MaxPeerRows {
		limit = flowdata.MaxPeerRows
	}
	var a args
	fq := flowdata.FlowQuery{From: from, To: to, Exporter: q.Exporter, LocalHosts: q.LocalHosts, Device: q.Device,
		Directions: []flow.Direction{flow.DirectionInbound, flow.DirectionOutbound, flow.DirectionInternal}}
	if q.Device != nil {
		fq.LocalHosts = nil
	} else if fq.LocalHosts == nil {
		fq.LocalHosts = []string{} // no subject, no Peers
	}
	// As in Rollups (rollup.Contributions): a Flow counts on the row of its Local Host, and
	// an Internal Flow also on its Peer's (role 1), as received and with no Flow. An Internal
	// Flow with both ends in the subject gives both rows.
	var localIn, peerIn string
	if q.Device != nil {
		localIn, peerIn = deviceWhere(&a, q.Device, "local_mac", "local_host"), deviceWhere(&a, q.Device, "peer_mac", "peer")
	} else {
		localIn, peerIn = "ifNull("+a.in("local_host", q.LocalHosts)+", 0)", "ifNull("+a.in("peer", q.LocalHosts)+", 0)"
	}
	where := flowWhere(fq, &a) // after subject: the placeholders are positional
	inWin, share := windowShare(from, to)
	query := fmt.Sprintf(`SELECT other, kind, protocol, svc, max(country), sumIf(sh * b, rx), sumIf(sh * b, NOT rx), sum(fl), sumIf(sh * b, sampled)
FROM (SELECT arrayJoin(arrayConcat(if(%[1]s, [0], []), if(direction = 3 AND %[2]s, [1], []))) AS role,
		if(role = 1, ifNull(local_host, ''), ifNull(peer, '')) AS other, if(direction = 3, 'local', 'remote') AS kind,
		protocol, %[3]s AS svc, if(direction = 3, '', peer_country) AS country,
		role = 1 OR direction = 1 AS rx, sampling_rate > 1 AS sampled, toFloat64(bytes) AS b,
		%[4]s AS sh, if(role = 0 AND %[5]s, 1.0, 0.0) AS fl
	FROM %[6]s WHERE %[7]s)
WHERE other != '' AND (sh > 0 OR fl > 0)
GROUP BY other, kind, protocol, svc
ORDER BY sum(sh * b) DESC, other, protocol, svc
LIMIT %[8]d`, localIn, peerIn, servicePortSQL, share, inWin, s.qual("flows"), where, limit+1)
	rows, err := s.read.Query(s.rctx(ctx), query, []any(a)...)
	if err != nil {
		return flowdata.PeersResult{}, fmt.Errorf("host peers query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r flowdata.PeerRow
		var kind string
		if err := rows.Scan(&r.Peer, &kind, &r.Protocol, &r.ServicePort, &r.Country, &r.ReceivedBytes, &r.SentBytes, &r.Flows, &r.EstimatedBytes); err != nil {
			return flowdata.PeersResult{}, err
		}
		if len(res.Items) == limit {
			res.Truncated = true
			break
		}
		r.Kind = flowdata.PeerKind(kind)
		r.TotalBytes = r.ReceivedBytes + r.SentBytes
		res.Items = append(res.Items, r)
	}
	return res, rows.Err()
}
