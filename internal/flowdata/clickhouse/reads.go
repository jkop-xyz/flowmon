package clickhouse

import (
	"context"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The reads. Each is added by the ticket named in its error, together with the test cases
// of flowdatatest that need it.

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

var _ flowdata.Store = (*Store)(nil)
