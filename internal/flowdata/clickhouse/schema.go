package clickhouse

import (
	"fmt"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// kind is the Go value a column holds in a flowdata.Row.
type kind uint8

const (
	kStr   kind = iota // string
	kNStr              // string, or nil for NULL
	kU8                // uint8
	kU16               // uint16
	kU32               // uint32
	kU64               // uint64
	kF64               // float64
	kBool              // bool
	kTime              // time.Time, UTC
	kStrs              // []string
	kBytes             // []byte, kept in a String
)

// column is one column of a table: its type in DDL, and what a Row holds for it.
type column struct {
	name, ddl string
	kind      kind
}

// spec is how a flowdata.Table lives in ClickHouse. Every table is partitioned by UTC day
// of its time column, so a day is a partition: ExportDay reads one, ReplaceDay swaps one
// in a single step, DropDay drops one. Hour Rollups and the other tables that the DuckDB
// engine keeps one per month are day partitions too: Days and DropDay give them the same
// month semantics (see dayops.go).
type spec struct {
	table flowdata.Table
	name  string
	cols  []column
	// part is the column the day is taken from.
	part string
	// order is the ORDER BY key, which for an aggregating table is also its row identity.
	order string
	// engine is the ENGINE clause, such as "MergeTree".
	engine string
	// agg is set for tables whose partial rows merge: it maps each non-key column to how
	// its rows combine (sum, min or max). Reads group by the key and combine, so they are
	// exact before the server has merged anything. Compact merges them for good.
	agg map[string]string
	// months is set for hour tables: a month of them is one partition in the DuckDB
	// engine, so Days lists every day of a month that has rows and a month goes with its
	// last day.
	months bool
	// extra is more DDL inside the column list, such as skip indexes.
	extra string
	// settings are table settings. Tables that Write fills with a deduplication token keep
	// the tokens of their last inserts, so a retry of an insert that did reach the server
	// is dropped.
	settings string
}

// dedup keeps the deduplication tokens of the last 1000 inserts of a table.
const dedup = `non_replicated_deduplication_window = 1000`

const (
	dt   = `DateTime64(6, 'UTC')`
	dtDD = `DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1))`
	lcs  = `LowCardinality(String)`
)

func str(name string) column  { return column{name, `String`, kStr} }
func lc(name string) column   { return column{name, lcs, kStr} }
func nstr(name string) column { return column{name, `Nullable(String)`, kNStr} }
func u8(name string) column   { return column{name, `UInt8`, kU8} }
func u16(name string) column  { return column{name, `UInt16`, kU16} }
func u32(name string) column  { return column{name, `UInt32`, kU32} }
func u64(name string) column  { return column{name, `UInt64`, kU64} }
func f64(name string) column  { return column{name, `Float64`, kF64} }
func boolean(name string) column {
	return column{name, `Bool`, kBool}
}
func tm(name string) column   { return column{name, dt, kTime} }
func tmDD(name string) column { return column{name, dtDD, kTime} }

// zs is a String that holds addresses, which compress better with ZSTD than LZ4.
func zs(name string) column  { return column{name, `String CODEC(ZSTD(1))`, kStr} }
func zns(name string) column { return column{name, `Nullable(String) CODEC(ZSTD(1))`, kNStr} }

// The raw Flow columns, with the choices measured in ADR 0010: times delta-coded, addresses
// in ZSTD, low-cardinality text as LowCardinality, the IPFIX fields in ZSTD(3).
var flowCols = []column{
	lc("exporter"), u32("observation_domain"), tmDD("received"), tmDD("export_time"), tmDD("start_ts"), tmDD("end_ts"),
	boolean("time_estimated"), zs("src"), zs("dst"), u16("src_port"), u16("dst_port"), u8("protocol"),
	zns("post_nat_src"), zns("post_nat_dst"), u16("post_nat_src_port"), u16("post_nat_dst_port"), u64("bytes"), u64("packets"),
	u32("ingress_interface"), u32("egress_interface"), u8("direction"), column{"local_host", `LowCardinality(Nullable(String))`, kNStr},
	boolean("local_is_exporter_host"), zns("peer"), u16("local_port"), u16("peer_port"), column{"fields", `String CODEC(ZSTD(3))`, kBytes},
	lc("peer_country"), u32("peer_asn"), u32("sampling_rate"), lc("local_mac"), lc("peer_mac"), lc("domain"),
}

var dnsCols = []column{
	column{"time", dtDD, kTime}, lc("source"), str("client"), str("client_name"), str("name"), str("registrable"), lc("qtype"), lc("status"),
	column{"answers", `Array(String)`, kStrs}, column{"cnames", `Array(String)`, kStrs}, boolean("blocked"), lc("reason"), lc("rule"), lc("upstream"),
	f64("elapsed_ms"), boolean("cached"), lc("protocol"),
}

var rollupCols = []column{
	column{"bucket", dtDD, kTime}, lc("exporter"), lc("local_host"), boolean("local_is_exporter_host"), u8("peer_kind"), lc("peer_local_host"),
	u32("peer_asn"), lc("peer_country"), u8("protocol"), u16("service_port"), f64("bytes_rx"), f64("bytes_tx"), f64("packets_rx"), f64("packets_tx"),
	u64("flows"), f64("estimated_rx"), f64("estimated_tx"), lc("local_mac"),
}

var domainCols = []column{
	column{"bucket", dtDD, kTime}, lc("exporter"), lc("local_host"), lc("local_mac"), str("registrable"),
	f64("bytes_rx"), f64("bytes_tx"), f64("packets_rx"), f64("packets_tx"), u64("flows"),
}

var ifaceCols = []column{
	column{"bucket", dtDD, kTime}, lc("source"), u32("if_index"), u64("in_octets"), u64("out_octets"), u64("in_packets"), u64("out_packets"),
	u64("in_errors"), u64("out_errors"), u64("in_discards"), u64("out_discards"), f64("seconds"),
}

var topRemoteCols = []column{
	lc("granularity"), column{"period", dtDD, kTime}, lc("exporter"), lc("local_host"), boolean("local_is_exporter_host"), str("remote_ip"),
	lc("peer_country"), u32("peer_asn"), f64("bytes_rx"), f64("bytes_tx"), f64("packets_rx"), f64("packets_tx"), f64("flows"),
	f64("estimated_rx"), f64("estimated_tx"),
}

// sums is every column of cols but the first n, which are the key, summed.
func sums(cols []column, key ...string) map[string]string {
	skip := map[string]bool{}
	for _, k := range key {
		skip[k] = true
	}
	m := map[string]string{}
	for _, c := range cols {
		if !skip[c.name] {
			m[c.name] = "sum"
		}
	}
	return m
}

var rollupKey = []string{"bucket", "exporter", "local_host", "local_is_exporter_host", "peer_kind", "peer_local_host", "peer_asn", "peer_country",
	"protocol", "service_port", "local_mac"}

// specs lists the tables of every flowdata.Table.
var specs = []*spec{
	{table: flowdata.TableFlows, name: "flows", cols: flowCols, part: "end_ts", order: "end_ts", engine: "MergeTree",
		extra: `INDEX idx_received received TYPE minmax GRANULARITY 1`, settings: dedup},
	{table: flowdata.TableDNS, name: "dns", cols: dnsCols, part: "time", order: "source, time", engine: "MergeTree"},
	{table: flowdata.TableRollupMinute, name: "rollup_minute", cols: rollupCols, part: "bucket", order: strings.Join(rollupKey, ", "),
		engine: "SummingMergeTree", agg: sums(rollupCols, rollupKey...), settings: dedup},
	{table: flowdata.TableRollupHour, name: "rollup_hour", cols: rollupCols, part: "bucket", order: strings.Join(rollupKey, ", "),
		engine: "SummingMergeTree", agg: sums(rollupCols, rollupKey...), months: true, settings: dedup},
	{table: flowdata.TableDomainMinute, name: "domain_minute", cols: domainCols, part: "bucket", order: "bucket, exporter, local_host, local_mac, registrable",
		engine: "SummingMergeTree", agg: sums(domainCols, "bucket", "exporter", "local_host", "local_mac", "registrable"), settings: dedup},
	{table: flowdata.TableDomainHour, name: "domain_hour", cols: domainCols, part: "bucket", order: "bucket, exporter, local_host, local_mac, registrable",
		engine: "SummingMergeTree", agg: sums(domainCols, "bucket", "exporter", "local_host", "local_mac", "registrable"), months: true, settings: dedup},
	{table: flowdata.TableIfaceMinute, name: "iface_minute", cols: ifaceCols, part: "bucket", order: "bucket, source, if_index",
		engine: "SummingMergeTree", agg: sums(ifaceCols, "bucket", "source", "if_index")},
	{table: flowdata.TableIfaceHour, name: "iface_hour", cols: ifaceCols, part: "bucket", order: "bucket, source, if_index",
		engine: "SummingMergeTree", agg: sums(ifaceCols, "bucket", "source", "if_index"), months: true},
	{table: flowdata.TableTopRemoteHour, name: "top_remote_hour", cols: topRemoteCols, part: "period", order: "period, exporter, local_host, remote_ip", engine: "MergeTree"},
	{table: flowdata.TableTopRemoteDay, name: "top_remote_day", cols: topRemoteCols, part: "period", order: "period, exporter, local_host, remote_ip", engine: "MergeTree"},
	{table: flowdata.TableHealthMinute, name: "health_minute", cols: []column{column{"bucket", dtDD, kTime}, lc("source"), lc("metric"), f64("value")},
		part: "bucket", order: "bucket, source, metric", engine: "MergeTree"},
	{table: flowdata.TableHealthHour, name: "health_hour", cols: []column{column{"bucket", dtDD, kTime}, lc("source"), lc("metric"),
		{"total", `SimpleAggregateFunction(sum, Float64)`, kF64}, {"n", `SimpleAggregateFunction(sum, UInt64)`, kU32},
		{"lo", `SimpleAggregateFunction(min, Float64)`, kF64}, {"hi", `SimpleAggregateFunction(max, Float64)`, kF64}},
		part: "bucket", order: "bucket, source, metric", engine: "AggregatingMergeTree",
		agg: map[string]string{"total": "sum", "n": "sum", "lo": "min", "hi": "max"}},
	{table: flowdata.TableSNMPHour, name: "snmp_hours", cols: []column{lc("exporter"), lc("if_name"), column{"hour", dtDD, kTime},
		{"in_octets", `SimpleAggregateFunction(sum, UInt64)`, kU64}, {"out_octets", `SimpleAggregateFunction(sum, UInt64)`, kU64},
		{"in_packets", `SimpleAggregateFunction(sum, UInt64)`, kU64}, {"out_packets", `SimpleAggregateFunction(sum, UInt64)`, kU64},
		{"complete", `SimpleAggregateFunction(min, Bool)`, kBool}},
		part: "hour", order: "exporter, if_name, hour", engine: "AggregatingMergeTree",
		agg: map[string]string{"in_octets": "sum", "out_octets": "sum", "in_packets": "sum", "out_packets": "sum", "complete": "min"}},
}

var specByTable = func() map[flowdata.Table]*spec {
	m := map[flowdata.Table]*spec{}
	for _, s := range specs {
		m[s.table] = s
	}
	return m
}()

// ddl is the CREATE TABLE statement of a table named name (qualified) shaped like s.
func (s *spec) ddl(name string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE IF NOT EXISTS %s (\n", name)
	for _, c := range s.cols {
		fmt.Fprintf(&b, "\t`%s` %s,\n", c.name, c.ddl)
	}
	if s.extra != "" {
		b.WriteString("\t" + s.extra + ",\n")
	}
	out := strings.TrimSuffix(b.String(), ",\n") + "\n"
	out += fmt.Sprintf(") ENGINE = %s\nPARTITION BY toYYYYMMDD(%s)\nORDER BY (%s)", s.engine, s.part, s.order)
	if s.settings != "" {
		out += "\nSETTINGS " + s.settings
	}
	return out
}

// colNames lists the column names, in Row order.
func (s *spec) colNames() string {
	names := make([]string, len(s.cols))
	for i, c := range s.cols {
		names[i] = "`" + c.name + "`"
	}
	return strings.Join(names, ", ")
}

// selectRows is the SELECT list and GROUP BY that read a table's rows in Row order, with
// partial rows of an aggregating table combined. groupBy is empty for a plain table.
func (s *spec) selectRows() (list, groupBy string) {
	if s.agg == nil {
		return s.colNames(), ""
	}
	var cols, keys []string
	for _, c := range s.cols {
		if fn, ok := s.agg[c.name]; ok {
			cols = append(cols, fmt.Sprintf("CAST(%s(`%s`) AS %s) AS `%s`", fn, c.name, castType(c), c.name))
		} else {
			cols = append(cols, "`"+c.name+"`")
			keys = append(keys, "`"+c.name+"`")
		}
	}
	return strings.Join(cols, ", "), strings.Join(keys, ", ")
}

// castType is the type an aggregated column is read as: what its Row value holds, since
// sum widens (a UInt32 sums to a UInt64).
func castType(c column) string {
	switch c.kind {
	case kU8:
		return "UInt8"
	case kU16:
		return "UInt16"
	case kU32:
		return "UInt32"
	case kU64:
		return "UInt64"
	case kF64:
		return "Float64"
	case kBool:
		return "Bool"
	}
	return c.ddl
}
