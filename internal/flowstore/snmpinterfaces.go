package flowstore

import (
	"context"
	"fmt"
	"time"

	"github.com/jkop-xyz/flowmon/internal/series"
)

// SNMPInterface is an interface of an SNMP source as last polled.
type SNMPInterface struct {
	Source   string    `json:"source"`
	IfIndex  uint32    `json:"ifIndex"`
	Name     string    `json:"name"`
	Alias    string    `json:"alias,omitempty"`
	Speed    uint64    `json:"speed"`
	Up       bool      `json:"up"`
	LastSeen time.Time `json:"lastSeen"`
}

// SNMPInterfaces returns an SNMP source's interfaces ("" for every source's), by name.
func (s *Store) SNMPInterfaces(ctx context.Context, source string) ([]SNMPInterface, error) {
	q := `SELECT source, if_index, name, alias, speed, up, last_seen FROM snmp_interfaces`
	var args []any
	if source != "" {
		q += ` WHERE source = ?`
		args = append(args, source)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY source, name, if_index`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SNMPInterface{}
	for rows.Next() {
		var i SNMPInterface
		if err := rows.Scan(&i.Source, &i.IfIndex, &i.Name, &i.Alias, &i.Speed, &i.Up, &i.LastSeen); err != nil {
			return nil, err
		}
		i.LastSeen = i.LastSeen.UTC()
		out = append(out, i)
	}
	return out, rows.Err()
}

// SaveInterfaces records interfaces as of now (series.InterfaceWriter). Their counters are
// Flow Data (flowdata.Store.WriteInterfaceSamples).
func (s *Store) SaveInterfaces(ctx context.Context, now time.Time, ifaces []series.Interface) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for _, i := range ifaces {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO snmp_interfaces VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (source, if_index) DO UPDATE SET name = excluded.name, alias = excluded.alias, speed = excluded.speed,
				up = excluded.up, last_seen = excluded.last_seen`,
			i.Source, i.IfIndex, i.Name, i.Alias, i.Speed, i.Up, now.UTC()); err != nil {
			return fmt.Errorf("saving interfaces: %w", err)
		}
	}
	return nil
}

// InterfaceNumbers returns the interface numbers an SNMP source's interfaces of that name
// have, for queries on Interface Counters.
func (s *Store) InterfaceNumbers(ctx context.Context, source, name string) ([]uint32, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT if_index FROM snmp_interfaces WHERE source = ? AND name = ? ORDER BY if_index`, source, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uint32
	for rows.Next() {
		var n uint32
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
