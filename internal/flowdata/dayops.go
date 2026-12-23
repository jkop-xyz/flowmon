package flowdata

import (
	"context"
	"time"
)

// Table is a kind of Flow Data that an engine keeps a partition of per UTC day. Retention,
// reprocessing, the disk cap and moving between engines work on days of tables through
// the day operations of Store, never on an engine's own tables.
//
// The values are the prefixes DuckDB names its tables with, which the Flow Store card
// shows when the cap drops a day.
type Table string

// Tables.
const (
	TableFlows        Table = "flows"
	TableDNS          Table = "dns"
	TableRollupMinute Table = "rollup_minute"
	TableRollupHour   Table = "rollup_hour"
	TableDomainMinute Table = "domain_minute"
	TableDomainHour   Table = "domain_hour"
	TableIfaceMinute  Table = "iface_minute"
	TableIfaceHour    Table = "iface_hour"
	// TableTopRemoteHour and TableTopRemoteDay are the Top Remote IPs lists of each period.
	TableTopRemoteHour Table = "top_remote_hour"
	TableTopRemoteDay  Table = "top_remote_day"
	TableHealthMinute  Table = "health_minute"
	TableHealthHour    Table = "health_hour"
	// TableSNMPHour is the SNMP counter deltas of each interface per hour.
	TableSNMPHour Table = "snmp_hours"
)

// Tables lists every Table.
var Tables = []Table{TableFlows, TableDNS, TableRollupMinute, TableRollupHour, TableDomainMinute, TableDomainHour,
	TableIfaceMinute, TableIfaceHour, TableTopRemoteHour, TableTopRemoteDay, TableHealthMinute, TableHealthHour, TableSNMPHour}

// Row is one row of a Table in the column order Columns gives, with Go values: string,
// bool, float64, []byte, time.Time (UTC), uint8, uint16, uint32 or uint64 for the column's
// width, []string for lists, and nil for NULL.
type Row []any

// Rows is a stream of batches of rows: it calls yield for each batch, in order, and
// returns the first error yield or the source returns.
type Rows func(yield func([]Row) error) error

// Columns names the columns of a Table's rows, in order.
func Columns(t Table) []string { return columns[t] }

var columns = map[Table][]string{
	TableFlows: {"exporter", "observation_domain", "received", "export_time", "start_ts", "end_ts", "time_estimated", "src", "dst",
		"src_port", "dst_port", "protocol", "post_nat_src", "post_nat_dst", "post_nat_src_port", "post_nat_dst_port", "bytes", "packets",
		"ingress_interface", "egress_interface", "direction", "local_host", "local_is_exporter_host", "peer", "local_port", "peer_port",
		"fields", "peer_country", "peer_asn", "sampling_rate", "local_mac", "peer_mac", "domain"},
	TableDNS: {"time", "source", "client", "client_name", "name", "registrable", "qtype", "status", "answers", "cnames", "blocked",
		"reason", "rule", "upstream", "elapsed_ms", "cached", "protocol"},
	TableRollupMinute: rollupColumnNames, TableRollupHour: rollupColumnNames,
	TableDomainMinute: domainColumnNames, TableDomainHour: domainColumnNames,
	TableIfaceMinute: ifaceColumnNames, TableIfaceHour: ifaceColumnNames,
	TableTopRemoteHour: topRemoteColumnNames, TableTopRemoteDay: topRemoteColumnNames,
	TableHealthMinute: {"bucket", "source", "metric", "value"},
	TableHealthHour:   {"bucket", "source", "metric", "total", "n", "lo", "hi"},
	TableSNMPHour:     {"exporter", "if_name", "hour", "in_octets", "out_octets", "in_packets", "out_packets", "complete"},
}

var rollupColumnNames = []string{"bucket", "exporter", "local_host", "local_is_exporter_host", "peer_kind", "peer_local_host", "peer_asn",
	"peer_country", "protocol", "service_port", "bytes_rx", "bytes_tx", "packets_rx", "packets_tx", "flows", "estimated_rx", "estimated_tx", "local_mac"}

var domainColumnNames = []string{"bucket", "exporter", "local_host", "local_mac", "registrable", "bytes_rx", "bytes_tx", "packets_rx", "packets_tx", "flows"}

var ifaceColumnNames = []string{"bucket", "source", "if_index", "in_octets", "out_octets", "in_packets", "out_packets", "in_errors",
	"out_errors", "in_discards", "out_discards", "seconds"}

var topRemoteColumnNames = []string{"granularity", "period", "exporter", "local_host", "local_is_exporter_host", "remote_ip", "peer_country",
	"peer_asn", "bytes_rx", "bytes_tx", "packets_rx", "packets_tx", "flows", "estimated_rx", "estimated_tx"}

// Days is what an engine offers per UTC day of a Table. Retention, reprocessing, the disk
// cap and moving data between engines use only these.
type Days interface {
	// Days lists the days the engine holds a partition of t for, oldest first. For
	// partitions longer than a day (hour Rollups are one table per month) that is every day
	// of the partition, with data or not.
	Days(ctx context.Context, t Table) ([]time.Time, error)
	// CountDay counts the rows of day. The partial rows of a Rollup that Compact merges into
	// one are counted once, whether it has run or not.
	CountDay(ctx context.Context, t Table, day time.Time) (int64, error)
	// ExportDay streams the rows of t that belong to day (by end time for Flows, by bucket
	// or period for the rest). A store move runs one for every Table at once, and yield may
	// block for minutes.
	ExportDay(ctx context.Context, t Table, day time.Time, yield func([]Row) error) error
	// ImportDay adds rows to day of t. It adds, so importing a day that has rows gives it
	// both; ReplaceDay is what makes a day equal to rows.
	ImportDay(ctx context.Context, t Table, day time.Time, rows Rows) error
	// ReplaceDay makes day of t exactly rows, in one step: readers see the old day or the
	// new one, never a mix. It is for a day nothing is written to meanwhile: what is would
	// be replaced too. RewriteDay is for the others.
	ReplaceDay(ctx context.Context, t Table, day time.Time, rows Rows) error
	// DropDay removes day of t, and says whether it freed a partition. Dropping a day of
	// raw Flows keeps what can't be rebuilt without them: the day's Top Remote IPs list is
	// built first. A partition longer than a day goes with its last day.
	DropDay(ctx context.Context, t Table, day time.Time) (dropped bool, err error)
	// SumDay adds up the SumColumns of t for day, in their order: the values a count of rows
	// can't see. A Table with no such columns, or no rows, gives zeros.
	SumDay(ctx context.Context, t Table, day time.Time) ([]float64, error)
	// NewestReceived is the latest arrival time of any stored raw Flow, or the zero time
	// when there is none. Retention judges which days are ahead of the clock by it.
	NewestReceived(ctx context.Context) (time.Time, error)
	// Size is the bytes the Flow Data takes, after space freed by dropped days is reusable.
	Size(ctx context.Context) (int64, error)
}

// SumColumns are the numeric columns of a Table whose sums a move compares between
// engines, per day, besides the row count: the values a half-written or lost write changes
// without changing how many rows there are. Sums add across the partial rows a Rollup
// holds before a merge, so they are exact at any time.
func SumColumns(t Table) []string {
	switch t {
	case TableFlows:
		return []string{"bytes", "packets"}
	case TableRollupMinute, TableRollupHour:
		return []string{"bytes_rx", "bytes_tx", "packets_rx", "packets_tx", "flows", "estimated_rx", "estimated_tx"}
	case TableDomainMinute, TableDomainHour:
		return []string{"bytes_rx", "bytes_tx", "packets_rx", "packets_tx", "flows"}
	case TableIfaceMinute, TableIfaceHour:
		return []string{"in_octets", "out_octets", "in_packets", "out_packets", "in_errors", "out_errors", "in_discards", "out_discards", "seconds"}
	case TableTopRemoteHour, TableTopRemoteDay:
		return []string{"bytes_rx", "bytes_tx", "flows"}
	case TableHealthMinute:
		return []string{"value"}
	case TableHealthHour:
		return []string{"total", "n"}
	case TableSNMPHour:
		return []string{"in_octets", "out_octets", "in_packets", "out_packets"}
	}
	return nil
}

// TopState is whether a Top Remote IPs period is built, and whether Flows were added to its
// period since (so it is built again). A move copies it with the list.
type TopState struct {
	Granularity string
	Period      time.Time
	Dirty       bool
}
