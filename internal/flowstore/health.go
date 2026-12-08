package flowstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/series"
)

// Device Health (ADR 0005) is each SNMP device's readings per minute (health_minute)
// and per hour (health_hour: total and count for the mean, and the extremes), under
// the Rollups' retentions. snmp_boots holds each device's boot time, so a restart is
// noticed even across Flowmon restarts; snmp_restarts lists them. snmp_wifi_clients is
// each device's Wi-Fi registrations as last polled, and snmp_software what it last said
// it runs.

// bootJitter is how far a boot time computed from two polls may differ without a
// restart: the uptime and the poll's clock aren't read at the same instant.
const bootJitter = 2 * time.Minute

// uptimeWrap is when a TimeTicks uptime (32 bits of 1/100 s) wraps: 497 days, which
// moves the computed boot time forward without a restart.
const uptimeWrap = time.Duration(1<<32) * 10 * time.Millisecond

// NoteHealth records what a poll says about a device's state: when it booted (a restart
// is noted when the boot time moved forward), its Wi-Fi registrations and the software
// it runs. The readings are Flow Data (flowdata.Store.WriteHealth).
func (s *Store) NoteHealth(ctx context.Context, h series.Health) (time.Time, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = tx.Rollback() }()
	restart, err := noteBoot(ctx, tx, h.Source, h.Boot.UTC())
	if err != nil {
		return time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM snmp_wifi_clients WHERE source = ?`, h.Source); err != nil {
		return time.Time{}, err
	}
	for _, c := range h.Wifi {
		if _, err := tx.ExecContext(ctx, `INSERT INTO snmp_wifi_clients VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			h.Source, c.MAC, c.IfIndex, c.Signal, c.TxRate, c.RxRate, c.Connected.Seconds(), h.At.UTC()); err != nil {
			return time.Time{}, fmt.Errorf("saving Wi-Fi clients: %w", err)
		}
	}
	if sw := h.Software; sw != nil {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO snmp_software VALUES (?, ?, ?, ?, ?, ?)`,
			h.Source, sw.Version, sw.Board, sw.Firmware, sw.FirmwareUpgrade, h.At.UTC()); err != nil {
			return time.Time{}, fmt.Errorf("saving the device's software: %w", err)
		}
	}
	return restart, tx.Commit()
}

// SoftwareNow is what a device last said it runs, and when.
type SoftwareNow struct {
	series.Software
	Seen time.Time
}

// Software returns what each SNMP device last said it runs, by source.
func (s *Store) Software(ctx context.Context) (map[string]SoftwareNow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, version, board, firmware, firmware_upgrade, seen FROM snmp_software`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SoftwareNow{}
	for rows.Next() {
		var src string
		var n SoftwareNow
		if err := rows.Scan(&src, &n.Version, &n.Board, &n.Firmware, &n.FirmwareUpgrade, &n.Seen); err != nil {
			return nil, err
		}
		n.Seen = n.Seen.UTC()
		out[src] = n
	}
	return out, rows.Err()
}

// noteBoot compares a poll's boot time with the stored one, and records a restart when
// it moved forward by more than jitter and an uptime wrap.
func noteBoot(ctx context.Context, tx *sql.Tx, source string, boot time.Time) (time.Time, error) {
	if boot.IsZero() {
		return time.Time{}, nil
	}
	var prev time.Time
	err := tx.QueryRowContext(ctx, `SELECT boot_at FROM snmp_boots WHERE source = ?`, source).Scan(&prev)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO snmp_boots VALUES (?, ?)`, source, boot)
		return time.Time{}, err
	case err != nil:
		return time.Time{}, err
	}
	prev = prev.UTC()
	d := boot.Sub(prev)
	switch {
	case d > bootJitter && !isWrap(d):
		if _, err := tx.ExecContext(ctx, `INSERT INTO snmp_restarts VALUES (?, ?) ON CONFLICT DO NOTHING`, source, boot); err != nil {
			return time.Time{}, err
		}
		_, err := tx.ExecContext(ctx, `UPDATE snmp_boots SET boot_at = ? WHERE source = ?`, boot, source)
		return boot, err
	case d < -bootJitter:
		// The clock went back, or the device's did: follow it without a restart.
		_, err := tx.ExecContext(ctx, `UPDATE snmp_boots SET boot_at = ? WHERE source = ?`, boot, source)
		return time.Time{}, err
	}
	return time.Time{}, nil
}

func isWrap(d time.Duration) bool {
	if d < uptimeWrap-bootJitter {
		return false
	}
	r := d % uptimeWrap
	return r < bootJitter || r > uptimeWrap-bootJitter
}

// Restarts returns when a device restarted in [from, to), oldest first.
func (s *Store) Restarts(ctx context.Context, source string, from, to time.Time) ([]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT restarted_at FROM snmp_restarts WHERE source = ? AND restarted_at >= ? AND restarted_at < ? ORDER BY restarted_at`,
		source, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []time.Time{}
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t.UTC())
	}
	return out, rows.Err()
}

// WifiClient is a station registered to an SNMP device as last polled.
type WifiClient struct {
	MAC       string `json:"mac"`
	IfIndex   uint32 `json:"ifIndex"`
	Interface string `json:"interface,omitempty"`
	// Signal is in dBm; rates in bits per second.
	Signal           int       `json:"signal"`
	TxRate           uint64    `json:"txRate"`
	RxRate           uint64    `json:"rxRate"`
	ConnectedSeconds float64   `json:"connectedSeconds"`
	Seen             time.Time `json:"seen"`
}

// WifiClients returns a device's Wi-Fi registrations, strongest signal first.
func (s *Store) WifiClients(ctx context.Context, source string) ([]WifiClient, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.mac, c.if_index, coalesce(i.name, ''), c.signal, c.tx_rate, c.rx_rate, c.connected_seconds, c.seen
		FROM snmp_wifi_clients c LEFT JOIN snmp_interfaces i USING (source, if_index) WHERE c.source = ?`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WifiClient{}
	for rows.Next() {
		var c WifiClient
		if err := rows.Scan(&c.MAC, &c.IfIndex, &c.Interface, &c.Signal, &c.TxRate, &c.RxRate, &c.ConnectedSeconds, &c.Seen); err != nil {
			return nil, err
		}
		c.Seen = c.Seen.UTC()
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Signal > out[j].Signal })
	return out, rows.Err()
}

// PruneState drops restarts and neighbor mappings older than the hour retention, the
// state that is kept as long as hour Rollups.
func (s *Store) PruneState(ctx context.Context, now time.Time, hour time.Duration) error {
	for _, q := range []string{
		`DELETE FROM snmp_restarts WHERE restarted_at < ?`,
		`DELETE FROM neighbors WHERE last_seen < ?`,
	} {
		if _, err := s.db.ExecContext(ctx, q, now.Add(-hour).UTC()); err != nil {
			return fmt.Errorf("state retention: %w", err)
		}
	}
	return nil
}

// Boots returns when each device last booted, as far as polling knows, by source.
func (s *Store) Boots(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, boot_at FROM snmp_boots`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var src string
		var at time.Time
		if err := rows.Scan(&src, &at); err != nil {
			return nil, err
		}
		out[src] = at.UTC()
	}
	return out, rows.Err()
}
