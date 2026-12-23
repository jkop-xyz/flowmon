# Split the Flow Store into Flow Data and state

The Flow Store holds two kinds of data that behave differently, so they are two packages behind two interfaces. Users still see one Flow Store.

- **Flow Data** is the bulk: raw Flows, Rollups, Domain Rollups, Top Remote IPs, DNS Queries, Interface Counters, Device Health readings and first-seen records. It is appended to in time order and dropped a day at a time. `internal/flowdata` is an interface of named operations that take and return Flowmon's own types and hold no SQL. `internal/flowdata/duckdb` is the engine that exists: the same file and the same tables as before, so a file from 2.6.0 opens with no data migration.
- **State** is Exporter decisions, Data Sources, settings, Devices and their addresses, Host Labels, interfaces, neighbors, SNMP settings and the notification Rules, Channels, Events, deliveries and Reports. It is small, updated and deleted in place, and collection needs it when an external database is down (ADR 0001). It stays in `internal/flowstore`, in the local DuckDB file, whichever engine holds Flow Data.

`internal/duckfile` owns the one DuckDB handle both share, the file's size, memory, checkpoint and snapshot, and the migration runner. Each package has its own migration track. State keeps `flowmon_migrations` at the numbers it had. Flow Data starts `flowdata_migrations` at the version the old single track had reached, so nothing runs again.

## Joins become parameters

A query that joined state to Flow Data in SQL can't do that when Flow Data is in another server. Such a query reads the state first, in Go, and passes it in: the Device state (router hops and merges) as `flowdata.Devices`, the MACs merged into a Device, the interface numbers of an interface name. Boot times and the Wi-Fi and software lists are read from state and added to the readings in Go.

## Day operations

Every Flow Data table is partitioned by UTC day behind `Days`, `CountDay`, `ExportDay`, `ImportDay`, `ReplaceDay` and `DropDay`. Retention and the disk cap are written once, in `flowdata`, with only these, so they work on any engine. Reprocessing is too, with `RewriteDay` and `Follow` added (`flowdata.ReprocessStore`), because it rewrites days that ingest is writing to. Moving data between engines uses the same operations.

## Sets: Flow Data with no day

Three pieces of Flow Data belong to no day: ASN Owner names, first-seen records and markers such as how far Domain Rollups are built. They are Sets, moved with `CountSet`, `ExportSet` and `ImportSet`, the same row format as a Table. SNMP hours are naturally per hour, so they are a Table (`snmp_hours`) with the day operations. A move loops over `flowdata.Tables` and then `flowdata.AllSets`, so a new piece of Flow Data is either in one of the two lists or the suite's move case fails.

`ImportSet` merges and is repeatable: a later-updated ASN Owner name wins, first-seen records keep the earliest first and latest last time, and a marker the engine already has is kept, because its own builds have moved it. `ImportDay` of SNMP hours replaces an hour the engine already has, since the source counted the whole hour.

Retention and the disk cap never drop a Set. First-seen records are the history that decides what is news, and dropping them would fire first-seen Events again for old traffic. The other two are one row per ASN and a few values. SNMP hours have no retention, as before: an hour is a few rows and Reconciliation reads hours older than the minute Interface Counters.

## Consequences

- A table that holds a month (hour Rollups) lists each of its days. Dropping a day of it frees nothing until its last day, as retention dropped the whole month before.
- Rollup counts from `CountDay` are exact whether or not `Compact` ran: the partial rows it merges count once per key.
- Top Remote IPs and Device Health readings are now dropped a day at a time, so they can stay up to a day longer than their retention.
- "Flow Data" is a name in the code and in this ADR only. The UI, the footer and the docs keep saying Flow Store.
