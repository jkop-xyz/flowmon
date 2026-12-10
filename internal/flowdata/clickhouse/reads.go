package clickhouse

import (
	"context"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The reads. Each is added by the ticket named in its error, together with the test cases
// of flowdatatest that need it.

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

var _ flowdata.Store = (*Store)(nil)
