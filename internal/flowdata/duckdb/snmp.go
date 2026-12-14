package duckdb

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// u64 is how a counter is passed as a query argument: database/sql refuses a uint64 with
// the high bit set, and counters are unsigned.
func u64(n uint64) string { return strconv.FormatUint(n, 10) }

// AddSNMPDelta adds counter deltas to an interface's hour. complete=false marks the
// hour incomplete for good.
func (s *Store) AddSNMPDelta(ctx context.Context, exporter netip.Addr, ifName string, d flowdata.SNMPHour) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO snmp_hours VALUES (?, ?, ?, ?::UBIGINT, ?::UBIGINT, ?::UBIGINT, ?::UBIGINT, ?)
		ON CONFLICT (exporter, if_name, hour) DO UPDATE SET
			in_octets = snmp_hours.in_octets + excluded.in_octets,
			out_octets = snmp_hours.out_octets + excluded.out_octets,
			in_packets = snmp_hours.in_packets + excluded.in_packets,
			out_packets = snmp_hours.out_packets + excluded.out_packets,
			complete = snmp_hours.complete AND excluded.complete`,
		exporter.String(), ifName, d.Hour.UTC().Truncate(time.Hour), u64(d.InOctets), u64(d.OutOctets), u64(d.InPackets), u64(d.OutPackets), d.Complete)
	return err
}

// SNMPHours returns an interface's hours in [from, to), oldest first.
func (s *Store) SNMPHours(ctx context.Context, exporter netip.Addr, ifName string, from, to time.Time) ([]flowdata.SNMPHour, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hour, in_octets, out_octets, in_packets, out_packets, complete FROM snmp_hours
		WHERE exporter = ? AND if_name = ? AND hour >= ? AND hour < ? ORDER BY hour`, exporter.String(), ifName, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []flowdata.SNMPHour
	for rows.Next() {
		var h flowdata.SNMPHour
		if err := rows.Scan(&h.Hour, &h.InOctets, &h.OutOctets, &h.InPackets, &h.OutPackets, &h.Complete); err != nil {
			return nil, err
		}
		h.Hour = h.Hour.UTC()
		out = append(out, h)
	}
	return out, rows.Err()
}

// FlowBytesByInterface sums raw Flow bytes per hour that entered or left through an
// interface number, by flow end time.
func (s *Store) FlowBytesByInterface(ctx context.Context, exporter netip.Addr, index uint32, from, to time.Time) (map[time.Time]flowdata.InterfaceHour, error) {
	out := map[time.Time]flowdata.InterfaceHour{}
	tables := s.tablesFor(from, to)
	if len(tables) == 0 {
		return out, nil
	}
	var parts []string
	for _, t := range tables {
		parts = append(parts, fmt.Sprintf(`SELECT end_ts, bytes, ingress_interface, egress_interface FROM %s WHERE exporter = $1 AND end_ts >= $2 AND end_ts < $3`, t))
	}
	q := `SELECT time_bucket(INTERVAL 1 HOUR, end_ts) AS h,
		sum(CASE WHEN ingress_interface = $4 THEN bytes ELSE 0 END)::DOUBLE,
		sum(CASE WHEN egress_interface = $4 THEN bytes ELSE 0 END)::DOUBLE
		FROM (` + strings.Join(parts, " UNION ALL ") + `) GROUP BY h`
	rows, err := s.db.QueryContext(ctx, q, exporter.String(), from.UTC(), to.UTC(), index)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h flowdata.InterfaceHour
		if err := rows.Scan(&h.Hour, &h.InBytes, &h.OutBytes); err != nil {
			return nil, err
		}
		h.Hour = h.Hour.UTC()
		out[h.Hour] = h
	}
	return out, rows.Err()
}

// importSNMPHours adds hours to snmp_hours. An hour the engine already has is replaced by
// the imported one: it comes from the engine being moved from, which counted the whole
// hour, while this one may have counted only the end of it.
func (s *Store) importSNMPHours(ctx context.Context, rows flowdata.Rows) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	err = rows(func(batch []flowdata.Row) error {
		for _, r := range batch {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO snmp_hours VALUES (?, ?, ?, ?::UBIGINT, ?::UBIGINT, ?::UBIGINT, ?::UBIGINT, ?)`,
				r[0], r[1], r[2], u64(r[3].(uint64)), u64(r[4].(uint64)), u64(r[5].(uint64)), u64(r[6].(uint64)), r[7]); err != nil {
				return fmt.Errorf("importing SNMP hours: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}
