package flowdata

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// What the search box (internal/search) finds in Flow Data. Each answer comes from small
// tables or memory, never from raw Flows, so a keystroke costs milliseconds. Names looked up
// come from the DNS log, which the caller bounds to recent days.

// RemoteSighting is what the Top Remote IPs keep about an address seen as a Peer.
type RemoteSighting struct {
	Country string
	ASN     uint32
	// ASNOrg is the ASN Owner's name, when known.
	ASNOrg   string
	LastSeen time.Time
}

// DomainHit is a Registrable Domain that Local Hosts exchanged traffic with.
type DomainHit struct {
	Domain string
	Bytes  float64
}

// DNSNameHit is a name DNS Data Sources logged lookups of.
type DNSNameHit struct {
	Name             string
	Lookups, Blocked int
}

// ASNHit is an ASN Owner.
type ASNHit struct {
	ASN  uint32
	Name string
}

// MatchASNs returns up to limit of owners whose name contains needle, or whose number is
// the one typed ("15169", "AS15169"), best match first: the number or the whole name,
// then a name that starts with needle, then the rest, each by ASN. An engine searches the
// ASN Owners it holds with it.
func MatchASNs(owners []ASNHit, needle string, limit int) []ASNHit {
	needle = strings.ToLower(strings.TrimSpace(needle))
	number := strings.TrimPrefix(needle, "as")
	var out []ASNHit
	for _, h := range owners {
		if strings.Contains(strings.ToLower(h.Name), needle) || (number != "" && fmt.Sprint(h.ASN) == number) {
			out = append(out, h)
		}
	}
	rank := func(h ASNHit) int {
		n := strings.ToLower(h.Name)
		switch {
		case fmt.Sprint(h.ASN) == number || n == needle:
			return 0
		case strings.HasPrefix(n, needle):
			return 1
		}
		return 2
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := rank(out[i]), rank(out[j]); ri != rj {
			return ri < rj
		}
		return out[i].ASN < out[j].ASN
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
