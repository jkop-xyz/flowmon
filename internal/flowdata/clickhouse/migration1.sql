CREATE TABLE IF NOT EXISTS `{db}`.flows (
	`exporter` LowCardinality(String),
	`observation_domain` UInt32,
	`received` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`export_time` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`start_ts` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`end_ts` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`time_estimated` Bool,
	`src` String CODEC(ZSTD(1)),
	`dst` String CODEC(ZSTD(1)),
	`src_port` UInt16,
	`dst_port` UInt16,
	`protocol` UInt8,
	`post_nat_src` Nullable(String) CODEC(ZSTD(1)),
	`post_nat_dst` Nullable(String) CODEC(ZSTD(1)),
	`post_nat_src_port` UInt16,
	`post_nat_dst_port` UInt16,
	`bytes` UInt64,
	`packets` UInt64,
	`ingress_interface` UInt32,
	`egress_interface` UInt32,
	`direction` UInt8,
	`local_host` LowCardinality(Nullable(String)),
	`local_is_exporter_host` Bool,
	`peer` Nullable(String) CODEC(ZSTD(1)),
	`local_port` UInt16,
	`peer_port` UInt16,
	`fields` String CODEC(ZSTD(3)),
	`peer_country` LowCardinality(String),
	`peer_asn` UInt32,
	`sampling_rate` UInt32,
	`local_mac` LowCardinality(String),
	`peer_mac` LowCardinality(String),
	`domain` LowCardinality(String),
	INDEX idx_received received TYPE minmax GRANULARITY 1
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(end_ts)
ORDER BY (end_ts)
SETTINGS non_replicated_deduplication_window = 1000
;;
CREATE TABLE IF NOT EXISTS `{db}`.dns (
	`time` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`source` LowCardinality(String),
	`client` String,
	`client_name` String,
	`name` String,
	`registrable` String,
	`qtype` LowCardinality(String),
	`status` LowCardinality(String),
	`answers` Array(String),
	`cnames` Array(String),
	`blocked` Bool,
	`reason` LowCardinality(String),
	`rule` LowCardinality(String),
	`upstream` LowCardinality(String),
	`elapsed_ms` Float64,
	`cached` Bool,
	`protocol` LowCardinality(String)
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(time)
ORDER BY (source, time)
;;
CREATE TABLE IF NOT EXISTS `{db}`.rollup_minute (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`exporter` LowCardinality(String),
	`local_host` LowCardinality(String),
	`local_is_exporter_host` Bool,
	`peer_kind` UInt8,
	`peer_local_host` LowCardinality(String),
	`peer_asn` UInt32,
	`peer_country` LowCardinality(String),
	`protocol` UInt8,
	`service_port` UInt16,
	`bytes_rx` Float64,
	`bytes_tx` Float64,
	`packets_rx` Float64,
	`packets_tx` Float64,
	`flows` UInt64,
	`estimated_rx` Float64,
	`estimated_tx` Float64,
	`local_mac` LowCardinality(String)
) ENGINE = SummingMergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, exporter, local_host, local_is_exporter_host, peer_kind, peer_local_host, peer_asn, peer_country, protocol, service_port, local_mac)
SETTINGS non_replicated_deduplication_window = 1000
;;
CREATE TABLE IF NOT EXISTS `{db}`.rollup_hour (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`exporter` LowCardinality(String),
	`local_host` LowCardinality(String),
	`local_is_exporter_host` Bool,
	`peer_kind` UInt8,
	`peer_local_host` LowCardinality(String),
	`peer_asn` UInt32,
	`peer_country` LowCardinality(String),
	`protocol` UInt8,
	`service_port` UInt16,
	`bytes_rx` Float64,
	`bytes_tx` Float64,
	`packets_rx` Float64,
	`packets_tx` Float64,
	`flows` UInt64,
	`estimated_rx` Float64,
	`estimated_tx` Float64,
	`local_mac` LowCardinality(String)
) ENGINE = SummingMergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, exporter, local_host, local_is_exporter_host, peer_kind, peer_local_host, peer_asn, peer_country, protocol, service_port, local_mac)
SETTINGS non_replicated_deduplication_window = 1000
;;
CREATE TABLE IF NOT EXISTS `{db}`.domain_minute (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`exporter` LowCardinality(String),
	`local_host` LowCardinality(String),
	`local_mac` LowCardinality(String),
	`registrable` String,
	`bytes_rx` Float64,
	`bytes_tx` Float64,
	`packets_rx` Float64,
	`packets_tx` Float64,
	`flows` UInt64
) ENGINE = SummingMergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, exporter, local_host, local_mac, registrable)
SETTINGS non_replicated_deduplication_window = 1000
;;
CREATE TABLE IF NOT EXISTS `{db}`.domain_hour (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`exporter` LowCardinality(String),
	`local_host` LowCardinality(String),
	`local_mac` LowCardinality(String),
	`registrable` String,
	`bytes_rx` Float64,
	`bytes_tx` Float64,
	`packets_rx` Float64,
	`packets_tx` Float64,
	`flows` UInt64
) ENGINE = SummingMergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, exporter, local_host, local_mac, registrable)
SETTINGS non_replicated_deduplication_window = 1000
;;
CREATE TABLE IF NOT EXISTS `{db}`.iface_minute (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`source` LowCardinality(String),
	`if_index` UInt32,
	`in_octets` UInt64,
	`out_octets` UInt64,
	`in_packets` UInt64,
	`out_packets` UInt64,
	`in_errors` UInt64,
	`out_errors` UInt64,
	`in_discards` UInt64,
	`out_discards` UInt64,
	`seconds` Float64
) ENGINE = SummingMergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, source, if_index)
;;
CREATE TABLE IF NOT EXISTS `{db}`.iface_hour (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`source` LowCardinality(String),
	`if_index` UInt32,
	`in_octets` UInt64,
	`out_octets` UInt64,
	`in_packets` UInt64,
	`out_packets` UInt64,
	`in_errors` UInt64,
	`out_errors` UInt64,
	`in_discards` UInt64,
	`out_discards` UInt64,
	`seconds` Float64
) ENGINE = SummingMergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, source, if_index)
;;
CREATE TABLE IF NOT EXISTS `{db}`.top_remote_hour (
	`granularity` LowCardinality(String),
	`period` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`exporter` LowCardinality(String),
	`local_host` LowCardinality(String),
	`local_is_exporter_host` Bool,
	`remote_ip` String,
	`peer_country` LowCardinality(String),
	`peer_asn` UInt32,
	`bytes_rx` Float64,
	`bytes_tx` Float64,
	`packets_rx` Float64,
	`packets_tx` Float64,
	`flows` Float64,
	`estimated_rx` Float64,
	`estimated_tx` Float64
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(period)
ORDER BY (period, exporter, local_host, remote_ip)
;;
CREATE TABLE IF NOT EXISTS `{db}`.top_remote_day (
	`granularity` LowCardinality(String),
	`period` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`exporter` LowCardinality(String),
	`local_host` LowCardinality(String),
	`local_is_exporter_host` Bool,
	`remote_ip` String,
	`peer_country` LowCardinality(String),
	`peer_asn` UInt32,
	`bytes_rx` Float64,
	`bytes_tx` Float64,
	`packets_rx` Float64,
	`packets_tx` Float64,
	`flows` Float64,
	`estimated_rx` Float64,
	`estimated_tx` Float64
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(period)
ORDER BY (period, exporter, local_host, remote_ip)
;;
CREATE TABLE IF NOT EXISTS `{db}`.health_minute (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`source` LowCardinality(String),
	`metric` LowCardinality(String),
	`value` Float64
) ENGINE = MergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, source, metric)
;;
CREATE TABLE IF NOT EXISTS `{db}`.health_hour (
	`bucket` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`source` LowCardinality(String),
	`metric` LowCardinality(String),
	`total` SimpleAggregateFunction(sum, Float64),
	`n` SimpleAggregateFunction(sum, UInt64),
	`lo` SimpleAggregateFunction(min, Float64),
	`hi` SimpleAggregateFunction(max, Float64)
) ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMMDD(bucket)
ORDER BY (bucket, source, metric)
;;
CREATE TABLE IF NOT EXISTS `{db}`.snmp_hours (
	`exporter` LowCardinality(String),
	`if_name` LowCardinality(String),
	`hour` DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
	`in_octets` SimpleAggregateFunction(sum, UInt64),
	`out_octets` SimpleAggregateFunction(sum, UInt64),
	`in_packets` SimpleAggregateFunction(sum, UInt64),
	`out_packets` SimpleAggregateFunction(sum, UInt64),
	`complete` SimpleAggregateFunction(min, Bool)
) ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMMDD(hour)
ORDER BY (exporter, if_name, hour)
