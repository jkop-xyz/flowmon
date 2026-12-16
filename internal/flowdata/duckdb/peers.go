package duckdb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// servicePortSQL mirrors flow.ServicePort over the columns local_port and peer_port.
const servicePortSQL = `CASE WHEN local_port = 0 THEN peer_port WHEN peer_port = 0 THEN local_port
	WHEN local_port <= 1023 AND peer_port > 1023 THEN local_port WHEN peer_port <= 1023 AND local_port > 1023 THEN peer_port
	ELSE least(local_port, peer_port) END`

// HostPeers lists a Local Host's or Device's Peers per service from raw Flows.
func (s *Store) HostPeers(ctx context.Context, q flowdata.PeersQuery) (flowdata.PeersResult, error) {
	if !q.To.After(q.From) || q.To.Sub(q.From) > flowdata.MaxRange {
		return flowdata.PeersResult{}, flowdata.ErrInvalidRange
	}
	from, to := q.From.UTC(), q.To.UTC()
	res := flowdata.PeersResult{From: from, To: to, Items: []flowdata.PeerRow{}}
	var firstRaw time.Time
	if days := s.rawDays(time.Time{}); len(days) > 0 {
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
	// Flows are filed by end time and spread over at most rollup.MaxSpread.
	tables := s.tablesFor(from, to.Add(rollup.MaxSpread))
	if len(tables) == 0 {
		return res, nil
	}
	a := &sqlArgs{}
	fq := flowdata.FlowQuery{From: from, To: to, Exporter: q.Exporter, LocalHosts: q.LocalHosts, Device: q.Device, DeviceMACs: q.DeviceMACs,
		Directions: []flow.Direction{flow.DirectionInbound, flow.DirectionOutbound, flow.DirectionInternal}}
	if q.Device != "" {
		fq.LocalHosts = nil
	} else if fq.LocalHosts == nil {
		fq.LocalHosts = []string{} // no subject, no Peers
	}
	where := flowWhere(fq, a)
	// As in Rollups (rollup.Contributions): a Flow counts on the row of its Local Host, and
	// an Internal Flow also on its Peer's, as received and with no Flow. An Internal Flow
	// with both ends in the subject gives both rows.
	localIn, peerIn := inList(a, "local_host", q.LocalHosts), inList(a, "peer", q.LocalHosts)
	if q.Device != "" {
		macs := macList(append([]string{q.Device}, q.DeviceMACs...))
		localIn, peerIn = "local_mac IN "+macs, "peer_mac IN "+macs
	}
	p0, p1 := a.add(from), a.add(to)
	inWindow, share := windowShare(p0, p1)
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT * FROM %s WHERE %s`, t, where)
	}
	query := fmt.Sprintf(`WITH f AS (
	SELECT direction, local_host, peer, bytes, coalesce(sampling_rate, 0) > 1 AS sampled, protocol, %[1]s AS svc,
		coalesce(peer_country, '') AS country, %[2]s AS share, %[3]s AS ended,
		coalesce(%[4]s, false) AS local_in, coalesce(direction = 3 AND %[5]s, false) AS peer_in
	FROM (%[6]s)),
t AS (
	SELECT peer AS other, CASE WHEN direction = 3 THEN 'local' ELSE 'remote' END AS kind, protocol, svc,
		CASE WHEN direction = 3 THEN '' ELSE country END AS country,
		CASE WHEN direction = 1 THEN bytes ELSE 0 END AS rx, CASE WHEN direction = 1 THEN 0 ELSE bytes END AS tx,
		sampled, share, CASE WHEN ended THEN 1.0 ELSE 0.0 END AS flows
	FROM f WHERE local_in
	UNION ALL
	SELECT local_host, 'local', protocol, svc, '', bytes, 0, sampled, share, 0.0 FROM f WHERE peer_in)
SELECT other, kind, protocol, svc, max(country), sum(share * rx), sum(share * tx), sum(flows),
	sum(CASE WHEN sampled THEN share * (rx + tx) ELSE 0 END)
FROM t WHERE other IS NOT NULL AND (share > 0 OR flows > 0)
GROUP BY other, kind, protocol, svc
ORDER BY sum(share * (rx + tx)) DESC, other, protocol, svc
LIMIT %[7]d`, servicePortSQL, share, inWindow, localIn, peerIn, strings.Join(parts, "\nUNION ALL\n"), limit+1)
	rows, err := s.db.QueryContext(ctx, query, a.args...)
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
