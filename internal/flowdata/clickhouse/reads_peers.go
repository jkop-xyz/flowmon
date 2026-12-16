package clickhouse

import (
	"context"
	"fmt"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// servicePortSQL mirrors flow.ServicePort over the columns local_port and peer_port.
const servicePortSQL = `multiIf(local_port = 0, peer_port, peer_port = 0, local_port,
	local_port <= 1023 AND peer_port > 1023, local_port, peer_port <= 1023 AND local_port > 1023, peer_port,
	least(local_port, peer_port))`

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
	if len(days) == 0 || from.Before(days[0]) || to.Sub(from) > flowdata.RawRemoteRange {
		return res, nil
	}
	res.Exact = true
	limit := q.Limit
	if limit <= 0 || limit > flowdata.MaxPeerRows {
		limit = flowdata.MaxPeerRows
	}
	var a args
	fq := flowdata.FlowQuery{From: from, To: to, Exporter: q.Exporter, LocalHosts: q.LocalHosts, Device: q.Device, DeviceMACs: q.DeviceMACs,
		Directions: []flow.Direction{flow.DirectionInbound, flow.DirectionOutbound, flow.DirectionInternal}}
	if q.Device != "" {
		fq.LocalHosts = nil
	} else if fq.LocalHosts == nil {
		fq.LocalHosts = []string{} // no subject, no Peers
	}
	// The subject is the Local Host, or the Peer of an Internal Flow it received; in the
	// first case the other end is the Peer. The bytes of an Internal Flow are sent by its Local Host.
	subject := "ifNull(" + a.in("local_host", q.LocalHosts) + ", 0)"
	if q.Device != "" {
		subject = a.in("local_mac", append([]string{q.Device}, q.DeviceMACs...))
	}
	where := flowWhere(fq, &a) // after subject: the placeholders are positional
	inWin, share := windowShare(from, to)
	query := fmt.Sprintf(`SELECT other, kind, protocol, svc, max(country), sumIf(sh * b, side = 'rx'), sumIf(sh * b, side = 'tx'),
	sum(fl), sumIf(sh * b, sampled)
FROM (SELECT %[1]s AS subj, if(direction = 3 AND NOT subj, ifNull(local_host, ''), ifNull(peer, '')) AS other, if(direction = 3, 'local', 'remote') AS kind,
		protocol, %[2]s AS svc, if(direction = 3, '', peer_country) AS country,
		if(direction = 1 OR (direction = 3 AND NOT subj), 'rx', 'tx') AS side, sampling_rate > 1 AS sampled, toFloat64(bytes) AS b,
		%[3]s AS sh, if(%[4]s, 1.0, 0.0) AS fl
	FROM %[5]s WHERE %[6]s)
WHERE other != '' AND (sh > 0 OR fl > 0)
GROUP BY other, kind, protocol, svc
ORDER BY sumIf(sh * b, true) DESC, other, protocol, svc
LIMIT %[7]d`, subject, servicePortSQL, share, inWin, s.qual("flows"), where, limit+1)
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

