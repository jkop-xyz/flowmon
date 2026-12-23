package flowdata

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/rollup"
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

// floor is how long t's days are kept at least, so that none goes that can still get Flows.
func (r Retention) floor(t Table, lateFor time.Duration) time.Duration {
	keep := r.of(t)
	switch {
	case keep == 0:
		return 0
	case t == TableFlows:
		return max(keep, lateFor)
	}
	return max(keep, lateFor+rollup.MaxSpread)
}

// past says whether the whole day is older than keep; zero keeps it.
func past(day time.Time, keep time.Duration, now time.Time) bool {
	return keep > 0 && day.Add(24*time.Hour).Before(now.Add(-keep))
}

// PartitionName names a dropped day of t as the Flow Store card shows it: raw Flows of a
// day are flows_20261201.
func PartitionName(t Table, day time.Time) string {
	if monthly(t) {
		return string(t) + "_" + day.UTC().Format("200601")
	}
	return string(t) + "_" + day.UTC().Format("20060102")
}

// monthly says whether a partition of t holds a month: the hour tables do, and go with the
// last day of their month.
func monthly(t Table) bool {
	return t == TableRollupHour || t == TableDomainHour || t == TableIfaceHour
}

// ApplyRetention drops every day older than its Table's retention, using only the day
// operations. Rollups are written by the same Write call as raw Flows. On DuckDB that is
// one transaction. ClickHouse has none, so there a raw day holds Flows that haven't been
// rolled up if the process died, or the batch was given up, between the inserts of one
// batch. Reprocess repairs it, and retention does not wait for it.
//
// A day that can still get Flows is kept, however short its retention: one that ended less
// than lateFor ago (ingest's Pipeline.LateFor), or for Rollups less than that and the time a
// Flow's bytes are spread over. A late Flow would otherwise bring the day back with only
// itself in it.
//
// Days whose partition starts more than a day ahead are dropped too, of every Table: Flows
// dated that far ahead are refused, but earlier versions stored them. "Ahead" is judged
// against the later of now and the newest stored arrival, so a host clock that is behind
// its own data doesn't make that data look ahead. Nothing is dropped for being ahead
// unless some raw day is current, so the clock and the stored data agree. It returns the
// names of the partitions it dropped.
func ApplyRetention(ctx context.Context, st Store, r Retention, now time.Time, lateFor time.Duration) ([]string, error) {
	ahead, err := aheadOf(ctx, st, now)
	if err != nil {
		return nil, err
	}
	var dropped []string
	// Top Remote IPs first: dropping a raw day builds the day's list, which the day lists'
	// own retention then judges.
	order := []Table{TableFlows, TableDNS, TableRollupMinute, TableRollupHour, TableDomainMinute, TableDomainHour,
		TableIfaceMinute, TableIfaceHour, TableTopRemoteHour, TableTopRemoteDay, TableHealthMinute, TableHealthHour, TableSNMPHour}
	for _, t := range order {
		keep := r.floor(t, lateFor)
		days, err := st.Days(ctx, t)
		if err != nil {
			return dropped, err
		}
		for _, day := range days {
			if !past(day, keep, now) && !ahead(t, day) {
				continue
			}
			ok, err := st.DropDay(ctx, t, day)
			if err != nil {
				return dropped, err
			}
			if ok && t != TableTopRemoteHour && t != TableTopRemoteDay && t != TableHealthMinute && t != TableHealthHour && t != TableSNMPHour {
				dropped = append(dropped, PartitionName(t, day))
			}
		}
	}
	sort.Strings(dropped)
	return dropped, nil
}

// aheadOf returns whether a day of a Table is in a partition that starts more than a day
// ahead of the later of now and the newest stored arrival. It says no for every day
// unless some raw day is current, and warns when the clock and the stored data disagree.
func aheadOf(ctx context.Context, st Store, now time.Time) (func(Table, time.Time) bool, error) {
	ref, err := st.NewestReceived(ctx)
	if err != nil {
		return nil, err
	}
	if ref.After(now) {
		slog.Warn("the host clock is behind the newest stored Flow; check the time on the Flowmon host",
			"now", now.UTC(), "newestReceived", ref)
	} else {
		ref = now
	}
	limit := ref.Add(24 * time.Hour)
	raw, err := st.Days(ctx, TableFlows)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(raw, func(day time.Time) bool { return !day.After(limit) }) {
		if len(raw) > 0 {
			slog.Warn("every Flow Store day is more than a day ahead of the clock; keeping them",
				"now", now.UTC(), "newestReceived", ref)
		}
		return func(Table, time.Time) bool { return false }, nil
	}
	return func(t Table, day time.Time) bool {
		if monthly(t) {
			day = Hour.Period(day)
		}
		return day.After(limit)
	}, nil
}
