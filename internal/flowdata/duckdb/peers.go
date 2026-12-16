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
	days := s.rawDays(time.Time{})
	if len(days) == 0 || from.Before(days[0]) || to.Sub(from) > flowdata.RawRemoteRange {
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
	// The subject is the Local Host, or the Peer of an Internal Flow it received; in the
	// first case the other end is the Peer. The bytes of an Internal Flow are sent by its Local Host.
	subject := inList(a, "local_host", q.LocalHosts)
	if q.Device != "" {
		subject = "local_mac IN " + macList(append([]string{q.Device}, q.DeviceMACs...))
	}
	p0, p1 := a.add(from), a.add(to)
	inWindow, share := windowShare(p0, p1)
	parts := make([]string, len(tables))
	for i, t := range tables {
		parts[i] = fmt.Sprintf(`SELECT * FROM %s WHERE %s`, t, where)
	}
	query := fmt.Sprintf(`WITH f AS (
	SELECT direction, bytes, coalesce(sampling_rate, 0) > 1 AS sampled, protocol, %[1]s AS svc,
		CASE WHEN direction = 3 AND NOT (%[2]s) THEN local_host ELSE peer END AS other,
		CASE WHEN direction = 3 THEN 'local' ELSE 'remote' END AS kind,
		CASE WHEN direction = 3 THEN '' ELSE coalesce(peer_country, '') END AS country,
		CASE WHEN direction = 1 OR (direction = 3 AND NOT (%[2]s)) THEN 'rx' ELSE 'tx' END AS side,
		%[3]s AS share, CASE WHEN %[4]s THEN 1.0 ELSE 0.0 END AS flows
	FROM (%[5]s))
SELECT other, kind, protocol, svc, max(country), sum(CASE WHEN side = 'rx' THEN share * bytes ELSE 0 END), sum(CASE WHEN side = 'tx' THEN share * bytes ELSE 0 END),
	sum(flows), sum(CASE WHEN sampled THEN share * bytes ELSE 0 END)
FROM f WHERE other IS NOT NULL AND (share > 0 OR flows > 0)
GROUP BY other, kind, protocol, svc
ORDER BY sum(share * bytes) DESC, other, protocol, svc
LIMIT %[6]d`, servicePortSQL, subject, share, inWindow, strings.Join(parts, "\nUNION ALL\n"), limit+1)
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
