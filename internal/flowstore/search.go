package flowstore

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// The state queries behind the search box (internal/search): Devices and the addresses
// they used. What it finds in Flow Data (Remote IPs, Registrable Domains, ASN Owners) is
// in flowdata. Each answers from small tables, never from raw Flows, so a keystroke costs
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
