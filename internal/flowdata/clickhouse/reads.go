package clickhouse

import (
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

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

var _ flowdata.Store = (*Store)(nil)
