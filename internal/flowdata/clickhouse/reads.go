package clickhouse

import (
	"context"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The reads. Each is added by the ticket named in its error, together with the test cases
// of flowdatatest that need it.

func (s *Store) FillDomains(context.Context, time.Time, func(local, remote netip.Addr, start time.Time) string) (int, error) {
	return 0, notYet(231, "Domain Attribution of stored Flows (an in-place update of raw Flows)")
}

func (s *Store) Bandwidth(context.Context, flowdata.BandwidthQuery) (flowdata.BandwidthResult, error) {
	return flowdata.BandwidthResult{}, notYet(230, "Bandwidth")
}

func (s *Store) Top(context.Context, flowdata.TopQuery) (flowdata.TopResult, error) {
	return flowdata.TopResult{}, notYet(230, "Top")
}

func (s *Store) UsageNow(context.Context, time.Time, time.Time, []netip.Prefix, int, flowdata.Devices) (flowdata.NowResult, error) {
	return flowdata.NowResult{}, notYet(230, "UsageNow")
}

func (s *Store) MinuteTraffic(context.Context, flowdata.TrafficKind, time.Time, time.Time, bool, string, flowdata.Devices) ([]flowdata.TrafficRow, error) {
	return nil, notYet(230, "MinuteTraffic")
}

func (s *Store) Flows(context.Context, flowdata.FlowQuery) (flowdata.FlowPage, error) {
	return flowdata.FlowPage{}, notYet(229, "Flows")
}

func (s *Store) Flow(context.Context, string) (flowdata.FlowDetail, error) {
	return flowdata.FlowDetail{}, notYet(229, "Flow")
}

func (s *Store) HostAddresses(context.Context, flowdata.HostQuery) ([]string, error) {
	return nil, notYet(232, "HostAddresses")
}

func (s *Store) HostTraffic(context.Context, flowdata.HostQuery) (flowdata.HostTrafficResult, error) {
	return flowdata.HostTrafficResult{}, notYet(232, "HostTraffic")
}

func (s *Store) HostDetail(context.Context, flowdata.HostQuery) (flowdata.HostSummary, error) {
	return flowdata.HostSummary{}, notYet(232, "HostDetail")
}

func (s *Store) TopRemoteIPs(context.Context, flowdata.RemoteQuery) (flowdata.RemoteResult, error) {
	return flowdata.RemoteResult{}, notYet(232, "TopRemoteIPs")
}

func (s *Store) RemoteIP(context.Context, netip.Addr, flowdata.RemoteQuery) (flowdata.RemoteDetail, error) {
	return flowdata.RemoteDetail{}, notYet(232, "RemoteIP")
}

func (s *Store) TopDomains(context.Context, flowdata.DomainQuery) (flowdata.DomainResult, error) {
	return flowdata.DomainResult{}, notYet(231, "TopDomains")
}

func (s *Store) LatestDNS(context.Context, string, time.Duration) (time.Time, []flowdata.DNSQuery, error) {
	return time.Time{}, nil, notYet(231, "LatestDNS")
}

// DNSQueries lists the queries in [from, to), oldest first. It is here, ahead of its
// ticket, because moving a day of DNS Queries between engines is checked by reading them.
func (s *Store) DNSQueries(ctx context.Context, from, to time.Time, limit int) ([]flowdata.DNSQuery, error) {
	sp := specByTable[flowdata.TableDNS]
	rows, err := s.read.Query(s.rctx(ctx), `SELECT `+sp.colNames()+` FROM `+s.table(sp)+`
		WHERE time >= fromUnixTimestamp64Micro(?, 'UTC') AND time < fromUnixTimestamp64Micro(?, 'UTC') ORDER BY time, source, client, name LIMIT ?`,
		from.UTC().UnixMicro(), to.UTC().UnixMicro(), uint64(max(limit, 0)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flowdata.DNSQuery
	for rows.Next() {
		hs := make([]any, len(sp.cols))
		for i, c := range sp.cols {
			hs[i] = holder(c.kind)
		}
		if err := rows.Scan(hs...); err != nil {
			return nil, err
		}
		r := make(flowdata.Row, len(hs))
		for i, c := range sp.cols {
			r[i] = value(c.kind, hs[i])
		}
		out = append(out, dnsQueryOf(r))
	}
	return out, rows.Err()
}

// dnsQueryOf is the DNS Query a row of TableDNS holds.
func dnsQueryOf(r flowdata.Row) flowdata.DNSQuery {
	q := flowdata.DNSQuery{Time: r[0].(time.Time), Source: r[1].(string), ClientName: r[3].(string), Name: r[4].(string), Registrable: r[5].(string),
		Type: r[6].(string), Status: r[7].(string), Blocked: r[10].(bool), Reason: r[11].(string), Rule: r[12].(string), Upstream: r[13].(string),
		Elapsed: time.Duration(r[14].(float64) * float64(time.Millisecond)), Cached: r[15].(bool), Protocol: r[16].(string)}
	q.Client, _ = netip.ParseAddr(r[2].(string))
	for _, a := range r[8].([]string) {
		if addr, err := netip.ParseAddr(a); err == nil {
			q.Answers = append(q.Answers, addr)
		}
	}
	if c := r[9].([]string); len(c) > 0 {
		q.CNAMEs = c
	}
	return q
}

func (s *Store) DNSSummary(context.Context, flowdata.DNSFilter) (flowdata.DNSSummary, error) {
	return flowdata.DNSSummary{}, notYet(231, "DNSSummary")
}

func (s *Store) DNSServers(context.Context, []string, time.Time, time.Time) ([]flowdata.DNSServer, error) {
	return nil, notYet(231, "DNSServers")
}

func (s *Store) DNSUses(context.Context, time.Time, time.Time, flowdata.Devices) ([]flowdata.DNSUse, error) {
	return nil, notYet(231, "DNSUses")
}

func (s *Store) RemoteNames(context.Context, netip.Addr, time.Time, time.Time, int) ([]flowdata.RemoteName, error) {
	return nil, notYet(231, "RemoteNames")
}

func (s *Store) SeenRemote(context.Context, netip.Addr) (flowdata.RemoteSighting, bool, error) {
	return flowdata.RemoteSighting{}, false, notYet(234, "SeenRemote")
}

func (s *Store) SearchDomains(context.Context, string, int) ([]flowdata.DomainHit, error) {
	return nil, notYet(234, "SearchDomains")
}

// SearchASNs reads the ASN Owner names, which are small enough to keep in memory.
func (s *Store) SearchASNs(needle string, limit int) []flowdata.ASNHit {
	s.mu.Lock()
	all := make([]flowdata.ASNHit, 0, len(s.asns))
	for asn, name := range s.asns {
		all = append(all, flowdata.ASNHit{ASN: asn, Name: name})
	}
	s.mu.Unlock()
	return flowdata.MatchASNs(all, needle, limit)
}

func (s *Store) BusyMACs(context.Context, time.Time, time.Time) ([]string, error) {
	return nil, notYet(232, "BusyMACs")
}

func (s *Store) InterfaceSeries(context.Context, string, uint32, time.Time, time.Time) ([]flowdata.InterfacePoint, error) {
	return nil, notYet(233, "InterfaceSeries")
}

func (s *Store) ReconciliationHours(context.Context, string, netip.Addr, string, []uint32, time.Time, time.Time) ([]flowdata.SNMPHour, error) {
	return nil, notYet(233, "ReconciliationHours")
}

func (s *Store) InterfacesNow(context.Context, string, time.Time) (map[uint32]flowdata.InterfaceNow, error) {
	return nil, notYet(233, "InterfacesNow")
}

func (s *Store) InterfacePeaks(context.Context, []flowdata.InterfaceRef, time.Time, time.Time, time.Duration) ([]flowdata.InterfacePeak, error) {
	return nil, notYet(233, "InterfacePeaks")
}

func (s *Store) LatestHealth(context.Context, string) (map[string]flowdata.HealthNow, error) {
	return nil, notYet(233, "LatestHealth")
}

func (s *Store) HealthSeries(context.Context, string, time.Time, time.Time) ([]flowdata.HealthPoint, error) {
	return nil, notYet(233, "HealthSeries")
}

func (s *Store) SNMPHours(context.Context, netip.Addr, string, time.Time, time.Time) ([]flowdata.SNMPHour, error) {
	return nil, notYet(233, "SNMPHours")
}

func (s *Store) FlowBytesByInterface(context.Context, netip.Addr, uint32, time.Time, time.Time) (map[time.Time]flowdata.InterfaceHour, error) {
	return nil, notYet(233, "FlowBytesByInterface")
}

func (s *Store) ObserveSeen(context.Context, flowdata.SeenSource, flowdata.Granularity, time.Time, time.Time, flowdata.Devices) ([]flowdata.Seen, error) {
	return nil, notYet(234, "ObserveSeen")
}

func (s *Store) OldestRollup(context.Context) (time.Time, error) {
	return time.Time{}, notYet(234, "OldestRollup")
}

func (s *Store) UnseenOf(context.Context, []flowdata.Seen, time.Time) ([]flowdata.Seen, map[string]bool, error) {
	return nil, nil, notYet(234, "UnseenOf")
}

func (s *Store) SeenOf(context.Context, string, []string, int) ([]flowdata.Seen, error) {
	return nil, notYet(234, "SeenOf")
}

var _ flowdata.Store = (*Store)(nil)
