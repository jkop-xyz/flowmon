package flowdata

import (
	"context"
	"sort"
	"time"
)

// Retention says how long each kind of data is kept.
type Retention struct {
	Raw    time.Duration
	Minute time.Duration
	Hour   time.Duration
	// DNS is how long DNS Queries are kept. 0 keeps them.
	DNS time.Duration
}

// DefaultRetention is 7 days of raw Flows, 90 days of minute and 2 years of hour Rollups,
// and 7 days of DNS Queries.
func DefaultRetention() Retention {
	return Retention{Raw: 7 * 24 * time.Hour, Minute: 90 * 24 * time.Hour, Hour: 730 * 24 * time.Hour, DNS: 7 * 24 * time.Hour}
}

// retentionOf is how long each Table's days are kept. Zero keeps them.
func (r Retention) of(t Table) time.Duration {
	switch t {
	case TableFlows:
		return r.Raw
	case TableDNS:
		return r.DNS
	case TableRollupMinute, TableDomainMinute, TableIfaceMinute, TableHealthMinute:
		return r.Minute
	case TableRollupHour, TableDomainHour, TableIfaceHour, TableHealthHour, TableTopRemoteDay:
		return r.Hour
	case TableTopRemoteHour:
		return TopRemoteHourRetention
	}
	// TableSNMPHour is kept, as it always was: an hour of counter deltas is a few rows, and
	// Reconciliation reads hours older than the Interface Counters kept by the minute.
	return 0
}

// PartitionName names a dropped day of t as the Flow Store card shows it: raw Flows of a
// day are flows_20261201.
func PartitionName(t Table, day time.Time) string {
	if t == TableRollupHour || t == TableDomainHour || t == TableIfaceHour {
		return string(t) + "_" + day.UTC().Format("200601")
	}
	return string(t) + "_" + day.UTC().Format("20060102")
}

// ApplyRetention drops every day older than its Table's retention, using only the day
// operations. Rollups are written by the same Write call as raw Flows, so a raw day holds
// Flows that haven't been rolled up only if the process died between the inserts of one
// batch. Neither engine wraps a batch in one transaction (DuckDB's Write appends the raw
// Flows and then each Rollup table with separate appenders; ClickHouse has none), so the
// gap exists on both. Reprocess repairs it, and retention does not wait for it. A raw day
// is kept until its day is more than safeAfter in the past (the largest Watermark), so late Flows aren't dropped with it. It
// returns the names of the partitions it dropped.
func ApplyRetention(ctx context.Context, st Store, r Retention, now time.Time, safeAfter time.Duration) ([]string, error) {
	var dropped []string
	// Top Remote IPs first: dropping a raw day builds the day's list, which the day lists'
	// own retention then judges.
	order := []Table{TableFlows, TableDNS, TableRollupMinute, TableRollupHour, TableDomainMinute, TableDomainHour,
		TableIfaceMinute, TableIfaceHour, TableTopRemoteHour, TableTopRemoteDay, TableHealthMinute, TableHealthHour}
	for _, t := range order {
		keep := r.of(t)
		if keep <= 0 {
			continue
		}
		days, err := st.Days(ctx, t)
		if err != nil {
			return dropped, err
		}
		for _, day := range days {
			end := day.Add(24 * time.Hour)
			if !end.Before(now.Add(-keep)) || (t == TableFlows && !end.Before(now.Add(-safeAfter))) {
				continue
			}
			ok, err := st.DropDay(ctx, t, day)
			if err != nil {
				return dropped, err
			}
			if ok && t != TableTopRemoteHour && t != TableTopRemoteDay && t != TableHealthMinute && t != TableHealthHour {
				dropped = append(dropped, PartitionName(t, day))
			}
		}
	}
	sort.Strings(dropped)
	return dropped, nil
}
