package flowstore

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// The queries behind the search box (internal/search). Each answers from what the Flow
// Store keeps in small tables or in memory, never from raw Flows, so a keystroke costs
// milliseconds on a store of any size.

// SearchableDevice is a Device the search can offer: not a router hop, and not a MAC
// that is counted as another Device.
type SearchableDevice struct {
	MAC flow.MAC
	// Address is the address it used last, and LastSeen when.
	Address  netip.Addr
	LastSeen time.Time
}

// SearchableDevices returns every Device, most recently seen first.
func (s *Store) SearchableDevices(ctx context.Context) ([]SearchableDevice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mac, arg_max(address, last_seen), max(last_seen) FROM device_addresses
		WHERE mac NOT IN (SELECT mac FROM router_macs) AND mac NOT IN (SELECT mac FROM device_merges)
		GROUP BY mac ORDER BY max(last_seen) DESC, mac`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SearchableDevice
	for rows.Next() {
		var d SearchableDevice
		var mac, addr string
		if err := rows.Scan(&mac, &addr, &d.LastSeen); err != nil {
			return nil, err
		}
		d.MAC, _ = flow.ParseMAC(mac)
		d.Address, _ = netip.ParseAddr(addr)
		d.LastSeen = d.LastSeen.UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}

// DevicesUsingAddressText returns the MACs of the Devices that used an address containing
// text, such as "192.168.88." or "2001:db8".
func (s *Store) DevicesUsingAddressText(ctx context.Context, text string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT mac FROM device_addresses WHERE contains(address, ?)`, strings.ToLower(text))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var mac string
		if err := rows.Scan(&mac); err != nil {
			return nil, err
		}
		out = append(out, mac)
	}
	return out, rows.Err()
}

// RemoteSighting is what the Top Remote IPs keep about an address seen as a Peer.
type RemoteSighting struct {
	Country string
	ASN     uint32
	// ASNOrg is the ASN Owner's name, when known.
	ASNOrg   string
	LastSeen time.Time
}

// SeenRemote reports whether ip was ever a Remote IP in the Top Remote IPs, with the
// country and ASN its Flows were stored with.
func (s *Store) SeenRemote(ctx context.Context, ip netip.Addr) (RemoteSighting, bool, error) {
	var r RemoteSighting
	var n int64
	var last *time.Time
	err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(max(peer_country), ''), coalesce(max(peer_asn), 0), max(period)
		FROM top_remote WHERE remote_ip = ?`, ip.Unmap().String()).Scan(&n, &r.Country, &r.ASN, &last)
	if err != nil || n == 0 {
		return RemoteSighting{}, false, err
	}
	if last != nil {
		r.LastSeen = last.UTC()
	}
	r.ASNOrg = s.ASNName(r.ASN)
	return r, true, nil
}

// DomainHit is a Registrable Domain that Local Hosts exchanged traffic with.
type DomainHit struct {
	Domain string
	Bytes  float64
}

// SearchDomains returns up to limit Registrable Domains containing needle, the busiest
// first, from the hourly Domain Rollups.
func (s *Store) SearchDomains(ctx context.Context, needle string, limit int) ([]DomainHit, error) {
	var parts []string
	var args []any
	s.mu.Lock()
	for name := range s.domainRollups {
		if strings.HasPrefix(name, "domain_hour_") {
			parts = append(parts, `SELECT registrable, bytes_rx + bytes_tx AS b FROM `+name+` WHERE registrable <> '' AND contains(registrable, $1)`)
		}
	}
	s.mu.Unlock()
	if len(parts) == 0 {
		return nil, nil
	}
	args = append(args, strings.ToLower(needle))
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT registrable, sum(b) FROM (%s) GROUP BY registrable
		ORDER BY (registrable = $1) DESC, starts_with(registrable, $1) DESC, sum(b) DESC, registrable LIMIT %d`,
		strings.Join(parts, " UNION ALL "), limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DomainHit
	for rows.Next() {
		var h DomainHit
		if err := rows.Scan(&h.Domain, &h.Bytes); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ASNHit is an ASN Owner.
type ASNHit struct {
	ASN  uint32
	Name string
}

// SearchASNs returns up to limit ASN Owners whose name contains needle, or whose number
// is the one typed ("15169", "AS15169"), best match first. It answers from memory.
func (s *Store) SearchASNs(needle string, limit int) []ASNHit {
	needle = strings.ToLower(strings.TrimSpace(needle))
	number := strings.TrimPrefix(needle, "as")
	// Copy under the lock; matching thousands of names doesn't need it.
	s.mu.Lock()
	all := make([]ASNHit, 0, len(s.asns))
	for asn, name := range s.asns {
		all = append(all, ASNHit{asn, name})
	}
	s.mu.Unlock()
	var out []ASNHit
	for _, h := range all {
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
