package flowstore

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
)

// SNMPConfig returns an Exporter's stored SNMP settings (JSON), or "" if none.
func (s *Store) SNMPConfig(ctx context.Context, exporter netip.Addr) (string, error) {
	var cfg string
	err := s.db.QueryRowContext(ctx, `SELECT config FROM snmp_configs WHERE exporter = ?`, exporter.String()).Scan(&cfg)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return cfg, err
}

// SNMPConfigs returns every stored SNMP setting by Exporter.
func (s *Store) SNMPConfigs(ctx context.Context) (map[netip.Addr]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT exporter, config FROM snmp_configs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[netip.Addr]string{}
	for rows.Next() {
		var exp, cfg string
		if err := rows.Scan(&exp, &cfg); err != nil {
			return nil, err
		}
		if a, err := netip.ParseAddr(exp); err == nil {
			out[a] = cfg
		}
	}
	return out, rows.Err()
}

// SetSNMPConfig stores an Exporter's SNMP settings; "" deletes them.
func (s *Store) SetSNMPConfig(ctx context.Context, exporter netip.Addr, cfg string) error {
	if cfg == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM snmp_configs WHERE exporter = ?`, exporter.String())
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO snmp_configs VALUES (?, ?)`, exporter.String(), cfg)
	return err
}
