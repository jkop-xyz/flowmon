package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// SeenRemote reports whether ip was ever a Remote IP in the Top Remote IPs, with the
// country and ASN its Flows were stored with.
func (s *Store) SeenRemote(ctx context.Context, ip netip.Addr) (flowdata.RemoteSighting, bool, error) {
	var r flowdata.RemoteSighting
	var n int64
	var last *time.Time
	err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(max(peer_country), ''), coalesce(max(peer_asn), 0), max(period)
		FROM top_remote WHERE remote_ip = ?`, ip.Unmap().String()).Scan(&n, &r.Country, &r.ASN, &last)
	if err != nil || n == 0 {
		return flowdata.RemoteSighting{}, false, err
	}
	if last != nil {
		r.LastSeen = last.UTC()
	}
	r.ASNOrg = s.ASNName(r.ASN)
	return r, true, nil
}

// SearchDomains returns up to limit Registrable Domains containing needle, the busiest
// first, from the hourly Domain Rollups.
func (s *Store) SearchDomains(ctx context.Context, needle string, limit int) ([]flowdata.DomainHit, error) {
	var parts []string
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
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT registrable, sum(b) FROM (%s) GROUP BY registrable
		ORDER BY (registrable = $1) DESC, starts_with(registrable, $1) DESC, sum(b) DESC, registrable LIMIT %d`,
		strings.Join(parts, " UNION ALL "), limit), strings.ToLower(needle))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flowdata.DomainHit
	for rows.Next() {
		var h flowdata.DomainHit
		if err := rows.Scan(&h.Domain, &h.Bytes); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SearchDNSNames returns up to limit names looked up since since that contain needle, from
// the DNS Names of the days that reach since. They count by the UTC day: since counts from
// the start of its day.
func (s *Store) SearchDNSNames(ctx context.Context, needle string, since time.Time, limit int) ([]flowdata.DNSNameHit, error) {
	var parts []string
	for _, t := range s.dnsTablesNewestFirst() {
		if day, _ := dnsDay(t); day.Add(24 * time.Hour).After(since) {
			// A name counts for itself, and for its Registrable Domain when that is another name.
			n := dnsNamesOf(t)
			parts = append(parts, `SELECT name AS v, lookups, blocked FROM `+n+` WHERE contains(name, $1)
				UNION ALL SELECT registrable, lookups, blocked FROM `+n+` WHERE registrable <> name AND contains(registrable, $1)`)
		}
	}
	if len(parts) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT v, sum(lookups)::BIGINT, sum(blocked)::BIGINT FROM (%s) WHERE v <> '' GROUP BY v
		ORDER BY (v = $1) DESC, starts_with(v, $1) DESC, sum(lookups) DESC, v LIMIT %d`,
		strings.Join(parts, " UNION ALL "), max(limit, 0)), strings.ToLower(needle))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flowdata.DNSNameHit
	for rows.Next() {
		var h flowdata.DNSNameHit
		if err := rows.Scan(&h.Name, &h.Lookups, &h.Blocked); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SearchASNs returns up to limit ASN Owners matching needle (flowdata.MatchASNs). It
// answers from memory.
func (s *Store) SearchASNs(needle string, limit int) []flowdata.ASNHit {
	// Copy under the lock; matching thousands of names doesn't need it.
	s.mu.Lock()
	all := make([]flowdata.ASNHit, 0, len(s.asns))
	for asn, name := range s.asns {
		all = append(all, flowdata.ASNHit{ASN: asn, Name: name})
	}
	s.mu.Unlock()
	return flowdata.MatchASNs(all, needle, limit)
}
