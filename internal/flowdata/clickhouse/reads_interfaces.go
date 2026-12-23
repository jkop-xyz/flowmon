package clickhouse

import (
	"context"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// The reads behind the Interface and SNMP pages: Interface Counters, Device Health, SNMP
// hours and Flow bytes by interface. iface_minute and iface_hour are summing tables that
// may hold several partial rows of a bucket until a merge, so every read groups by the
// key and sums.

func ifaceTable(g flowdata.Granularity) *spec {
	if g == flowdata.Hour {
		return specByTable[flowdata.TableIfaceHour]
	}
	return specByTable[flowdata.TableIfaceMinute]
}

// InterfaceSeries returns an interface's counters over [from, to), and how wide the buckets
// are: a minute for ranges under a day, an hour otherwise or where the minutes are gone
// (flowdata.CounterGranularity). Buckets without samples are left out.
func (s *Store) InterfaceSeries(ctx context.Context, source string, ifIndex uint32, from, to time.Time) ([]flowdata.InterfacePoint, time.Duration, error) {
	if !to.After(from) || to.Sub(from) > flowdata.MaxRange {
		return nil, 0, flowdata.ErrInvalidRange
	}
	g, err := flowdata.CounterGranularity(ctx, s, from, to)
	if err != nil {
		return nil, 0, err
	}
	var a args
	rows, err := s.read.Query(s.rctx(ctx), `SELECT bucket, toFloat64(sum(in_octets)), toFloat64(sum(out_octets)),
			sum(in_errors + out_errors), sum(in_discards + out_discards), sum(seconds)
		FROM `+s.table(ifaceTable(g))+` WHERE source = `+a.add(source)+` AND if_index = `+a.add(ifIndex)+
		` AND bucket >= `+a.time(from.UTC().Truncate(g.Bucket()))+` AND bucket < `+a.time(to)+`
		GROUP BY bucket ORDER BY bucket`, a...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []flowdata.InterfacePoint{}
	for rows.Next() {
		var p flowdata.InterfacePoint
		var secs float64
		if err := rows.Scan(&p.T, &p.InOctets, &p.OutOctets, &p.Errors, &p.Discards, &secs); err != nil {
			return nil, 0, err
		}
		p.T = p.T.UTC()
		if secs > 0 {
			p.InBps, p.OutBps = p.InOctets*8/secs, p.OutOctets*8/secs
		}
		p.Coverage = min(secs/g.Bucket().Seconds(), 1)
		out = append(out, p)
	}
	return out, g.Bucket(), rows.Err()
}

// completeHour is how many seconds of an hour polling must cover for Reconciliation to
// trust it: all but a missed poll or so.
const completeHour = 59 * 60

// ReconciliationHours returns an interface's hours in [from, to), oldest first: from the
// hour Interface Counters of source, and for hours they don't have, from snmp_hours,
// which Exporters' own SNMP polling kept before SNMP moved onto Data Sources.
func (s *Store) ReconciliationHours(ctx context.Context, source string, exporter netip.Addr, ifName string, ifIndexes []uint32, from, to time.Time) ([]flowdata.SNMPHour, error) {
	byHour := map[time.Time]flowdata.SNMPHour{}
	if source != "" && len(ifIndexes) > 0 {
		var a args
		rows, err := s.read.Query(s.rctx(ctx), `SELECT bucket, sum(in_octets), sum(out_octets), sum(in_packets), sum(out_packets), sum(seconds)
			FROM `+s.table(ifaceTable(flowdata.Hour))+` WHERE source = `+a.add(source)+` AND if_index IN (`+a.add(ifIndexes)+`) AND bucket >= `+a.time(from)+
			` AND bucket < `+a.time(to)+` GROUP BY bucket`, a...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var h flowdata.SNMPHour
			var secs float64
			if err := rows.Scan(&h.Hour, &h.InOctets, &h.OutOctets, &h.InPackets, &h.OutPackets, &secs); err != nil {
				rows.Close()
				return nil, err
			}
			h.Hour, h.Complete = h.Hour.UTC(), secs >= completeHour
			byHour[h.Hour] = h
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	old, err := s.SNMPHours(ctx, exporter, ifName, from, to)
	if err != nil {
		return nil, err
	}
	for _, h := range old {
		if _, ok := byHour[h.Hour]; !ok {
			byHour[h.Hour] = h
		}
	}
	out := make([]flowdata.SNMPHour, 0, len(byHour))
	for _, h := range byHour {
		out = append(out, h)
	}
	slices.SortFunc(out, func(x, y flowdata.SNMPHour) int { return x.Hour.Compare(y.Hour) })
	return out, nil
}

// InterfacesNow returns each interface of source with counters in the hour before now:
// its latest minute's rates and the hour's errors and discards.
func (s *Store) InterfacesNow(ctx context.Context, source string, now time.Time) (map[uint32]flowdata.InterfaceNow, error) {
	from := now.Add(-time.Hour).UTC()
	// The engines agree on the end: counters of the day now falls in count, those after it don't.
	end := now.UTC().Truncate(24 * time.Hour)
	if end.Before(now) {
		end = end.Add(24 * time.Hour)
	}
	var a args
	rows, err := s.read.Query(s.rctx(ctx), `WITH m AS (SELECT if_index, bucket, sum(in_octets) AS i, sum(out_octets) AS o, sum(seconds) AS secs,
			sum(in_errors + out_errors) AS e, sum(in_discards + out_discards) AS d
		FROM `+s.table(ifaceTable(flowdata.Minute))+` WHERE source = `+a.add(source)+` AND bucket >= `+a.time(from)+` AND bucket < `+a.time(end)+` GROUP BY if_index, bucket HAVING secs > 0)
		SELECT if_index, max(bucket), argMax(i * 8 / secs, bucket), argMax(o * 8 / secs, bucket), sum(e), sum(d)
		FROM m GROUP BY if_index`, a...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint32]flowdata.InterfaceNow{}
	for rows.Next() {
		var n flowdata.InterfaceNow
		if err := rows.Scan(&n.IfIndex, &n.At, &n.InBps, &n.OutBps, &n.HourErrors, &n.HourDiscards); err != nil {
			return nil, err
		}
		n.At = n.At.UTC()
		out[n.IfIndex] = n
	}
	return out, rows.Err()
}

// DuckDB's time_bucket counts steps from Monday 2000-01-03, and so do the peaks: a step
// that doesn't divide a week would otherwise cut its buckets elsewhere.
const bucketOrigin int64 = 946857600

// InterfacePeaks returns, per step bucket in [from, to), the highest one-minute rate of
// the sum of ifaces, in and out apart. It reads minute counters only, so buckets past
// minute retention are absent. A minute's rate per interface is its octets over the
// seconds polling covered; minutes without coverage count for nothing.
func (s *Store) InterfacePeaks(ctx context.Context, ifaces []flowdata.InterfaceRef, from, to time.Time, step time.Duration) ([]flowdata.InterfacePeak, error) {
	if !to.After(from) || to.Sub(from) > flowdata.MaxRange || step <= flowdata.Minute.Bucket() {
		return nil, flowdata.ErrInvalidRange
	}
	out := []flowdata.InterfacePeak{}
	if len(ifaces) == 0 {
		return out, nil
	}
	var a args
	pairs := make([]string, len(ifaces))
	for i, r := range ifaces {
		pairs[i] = `(` + a.add(r.Source) + `, ` + a.add(r.IfIndex) + `)`
	}
	secs := int64(step / time.Second)
	where := ` AND bucket >= ` + a.time(from.UTC().Truncate(step)) + ` AND bucket < ` + a.time(to)
	div, mul := a.add(secs), a.add(secs)
	rows, err := s.read.Query(s.rctx(ctx), `WITH m AS (
			SELECT bucket, sum(in_octets) AS i, sum(out_octets) AS o, sum(seconds) AS secs
			FROM `+s.table(ifaceTable(flowdata.Minute))+` WHERE (source, if_index) IN (`+strings.Join(pairs, `, `)+`)`+where+`
			GROUP BY bucket, source, if_index HAVING secs > 0),
		per AS (SELECT bucket, sum(i * 8 / secs) AS in_bps, sum(o * 8 / secs) AS out_bps FROM m GROUP BY bucket)
		SELECT toDateTime64(`+itoa(bucketOrigin)+` + intDiv(toUnixTimestamp(bucket) - `+itoa(bucketOrigin)+`, `+div+`) * `+mul+`, 6, 'UTC') AS b, max(in_bps), max(out_bps)
		FROM per GROUP BY b ORDER BY b`, a...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p flowdata.InterfacePeak
		if err := rows.Scan(&p.T, &p.InBps, &p.OutBps); err != nil {
			return nil, err
		}
		p.T = p.T.UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// LatestHealth returns each device's latest minute of readings ("" for every device's).
// Boot is left nil: when a device booted is state (flowstore.Boots).
func (s *Store) LatestHealth(ctx context.Context, source string) (map[string]flowdata.HealthNow, error) {
	var where string
	var a args
	if source != "" {
		where = ` WHERE source = ` + a.add(source)
	}
	t := s.table(specByTable[flowdata.TableHealthMinute])
	rows, err := s.read.Query(s.rctx(ctx), `SELECT source, bucket, metric, value FROM `+t+`
		WHERE (source, bucket) IN (SELECT source, max(bucket) FROM `+t+where+` GROUP BY source)`+strings.ReplaceAll(where, `WHERE`, `AND`), append(a, a...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]flowdata.HealthNow{}
	for rows.Next() {
		var src, metric string
		var when time.Time
		var v float64
		if err := rows.Scan(&src, &when, &metric, &v); err != nil {
			return nil, err
		}
		n, ok := out[src]
		if !ok {
			n = flowdata.HealthNow{At: when.UTC(), Metrics: map[string]float64{}}
		}
		n.Metrics[metric] = v
		out[src] = n
	}
	return out, rows.Err()
}

// HealthSeries returns a device's readings over [from, to), and how wide the buckets are: a
// minute for ranges under a day, an hour otherwise or where the minutes are gone
// (flowdata.HealthGranularity). Buckets without a poll are left out.
func (s *Store) HealthSeries(ctx context.Context, source string, from, to time.Time) ([]flowdata.HealthPoint, time.Duration, error) {
	if !to.After(from) || to.Sub(from) > flowdata.MaxRange {
		return nil, 0, flowdata.ErrInvalidRange
	}
	g, err := flowdata.HealthGranularity(ctx, s, from, to)
	if err != nil {
		return nil, 0, err
	}
	table, sel := specByTable[flowdata.TableHealthMinute], `bucket, metric, value`
	if g == flowdata.Hour {
		table, sel = specByTable[flowdata.TableHealthHour], `bucket, metric, sum(total) / sum(n)`
	}
	var a args
	q := `SELECT ` + sel + ` FROM ` + s.table(table) + ` WHERE source = ` + a.add(source) + ` AND bucket >= ` + a.time(from.UTC().Truncate(g.Bucket())) + ` AND bucket < ` + a.time(to)
	if g == flowdata.Hour {
		q += ` GROUP BY bucket, metric`
	}
	rows, err := s.read.Query(s.rctx(ctx), q+` ORDER BY bucket`, a...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []flowdata.HealthPoint{}
	for rows.Next() {
		var t time.Time
		var metric string
		var v float64
		if err := rows.Scan(&t, &metric, &v); err != nil {
			return nil, 0, err
		}
		t = t.UTC()
		if len(out) == 0 || !out[len(out)-1].T.Equal(t) {
			out = append(out, flowdata.HealthPoint{T: t, Metrics: map[string]float64{}})
		}
		out[len(out)-1].Metrics[metric] = v
	}
	return out, g.Bucket(), rows.Err()
}

// SNMPHours returns an interface's hours in [from, to), oldest first.
func (s *Store) SNMPHours(ctx context.Context, exporter netip.Addr, ifName string, from, to time.Time) ([]flowdata.SNMPHour, error) {
	var a args
	rows, err := s.read.Query(s.rctx(ctx), `SELECT hour, sum(in_octets), sum(out_octets), sum(in_packets), sum(out_packets), min(complete)
		FROM `+s.table(specByTable[flowdata.TableSNMPHour])+` WHERE exporter = `+a.add(exporter.String())+` AND if_name = `+a.add(ifName)+` AND hour >= `+a.time(from)+` AND hour < `+a.time(to)+`
		GROUP BY hour ORDER BY hour`, a...)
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
	var a args
	rows, err := s.read.Query(s.rctx(ctx), `SELECT toStartOfHour(end_ts), sumIf(bytes, ingress_interface = `+a.add(index)+`), sumIf(bytes, egress_interface = `+a.add(index)+`)
		FROM `+s.table(specByTable[flowdata.TableFlows])+` WHERE exporter = `+a.add(exporter.String())+` AND end_ts >= `+a.time(from)+` AND end_ts < `+a.time(to)+`
		GROUP BY 1`, a...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[time.Time]flowdata.InterfaceHour{}
	for rows.Next() {
		var h flowdata.InterfaceHour
		var in, outB uint64
		if err := rows.Scan(&h.Hour, &in, &outB); err != nil {
			return nil, err
		}
		h.Hour = h.Hour.UTC()
		h.InBytes, h.OutBytes = float64(in), float64(outB)
		out[h.Hour] = h
	}
	return out, rows.Err()
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
