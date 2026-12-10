# Storage engines: a registry, connections in state, and ClickHouse

Status: accepted (2026-12-09). Part of epic #213; ticket #223. The epic's text calls this ADR 0009, but 0009 was taken by the Flow Data split (#247), so this is 0010. It builds on ADR 0008 (the Log Store) and ADR 0009 (Flow Data and state).

Large installs can keep logs and flow data in an external ClickHouse. This ADR covers what every later ticket relies on: how an engine is described, where its connection lives, and which server versions are supported. It moves no data.

## Decisions

- **An engine registers itself.** `internal/storeengine` holds `Engine`: a name (`clickhouse`, what `/api/status` reports), a label, its connection `Field`s (key, label, type, default, help, and whether the value is secret) and a `Ping`. `main` builds one `Registry` from the engine packages. The settings card is built from that list, so a new engine is a package plus one line in `main`, with no frontend work. The built-in DuckDB isn't in the registry because it needs no connection.
- **Ping checks four things and answers in words.** It reports one `Outcome`: `ok`, `unreachable`, `wrong-login`, `missing-right`, `too-old` or `failed`, each with a message a person can act on. ClickHouse's Ping connects, signs in, reads `version()`, then proves the rights by creating a scratch table in the target database, inserting, reading and dropping it, naming the first right that is missing. If the database doesn't exist it creates it. Creating it needs a right that a user working only inside an existing database may lack, so it looks first.
- **Connections live in state.** The Flow Store's local DuckDB file has a `storage_connections` table (state migration 32; it was 31 until the log Rules release took 30). They are known at start, before anything connects, and collection never depends on them (ADR 0001). Secret fields are sealed one by one with `internal/secret`, as Data Source and Channel secrets are. Nothing sends a secret to the browser: the list says which are set, and Test with a saved or environment connection fills empty secrets from the stored ones, but only while host, port, user and TLS are unchanged: a field marked `Endpoint` that differs from the stored value makes the request fail on the secret until it is typed again, so a stored secret never goes to another endpoint (the same rule as Data Sources).
- **The environment wins.** `FLOWMON_<ENGINE>_<FIELD>` (`FLOWMON_CLICKHOUSE_HOST`, and so on; a secret also reads `_FILE`) defines a connection with the engine's name as its id. While any is set, saved connections of that engine are ignored and the page can't add one, and the page shows it as read-only. Wrong values stop the start with a configuration error naming the variable.
- **Settings are checked once, in `Engine.Resolve`**: required fields, whole numbers within a field's `Min` and `Max` (a port is 1 to 65535, with no leading `+`), booleans, and a field's own `Check` (the ClickHouse database name). The same check runs for Add, Test and the environment variables, so a bad `FLOWMON_CLICKHOUSE_*` value stops the start with the variable named.
- **The client is `clickhouse-go/v2`, native protocol.** It is pure Go, so the arm64 build is unaffected. The port is the native one (9000, 9440 with TLS), not HTTP's 8123.
- **Minimum ClickHouse is 24.8**, a long-term support release. CI runs 25.8, the current LTS. Later tickets may rely on what 24.8 has. Raising the minimum is a new ADR, because it strands installs.
- **Tests get a real server and their own database.** `clickhousetest.NewDatabase(t)` makes `flowmon_test_<random>` on the server named by `FLOWMON_TEST_CLICKHOUSE_ADDR`, `_USER` and `_PASSWORD`, and drops it afterwards. Without the address the test skips, or fails when CI is set. CI sets it, runs a ClickHouse service container and checks that it answers `SELECT 1`. A test of the too-old answer uses a second, older server at `FLOWMON_TEST_CLICKHOUSE_OLD_ADDR` and skips without it.
- **The footer already names each store's engine** from `/api/status` (ADR 0008), so it needs no change here.

## Running ClickHouse locally

```
docker run -d --rm --name ch -p 127.0.0.1:19000:9000 \
  -e CLICKHOUSE_USER=flowmon -e CLICKHOUSE_PASSWORD=<password> -e CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1 \
  clickhouse/clickhouse-server:25.8
FLOWMON_TEST_CLICKHOUSE_ADDR=127.0.0.1:19000 FLOWMON_TEST_CLICKHOUSE_USER=flowmon FLOWMON_TEST_CLICKHOUSE_PASSWORD=<password> go test ./...
```

## Consequences

- Test creates the database when it's missing, so pressing Test on a new connection changes the server. Only an empty database appears, and Flowmon would create it later anyway.
- A user who may create tables but not drop them leaves the scratch table behind and sees the missing `DROP TABLE` right named. Flowmon needs that right later for retention.
- If `secret.key` is replaced, a saved connection's password no longer opens. The row shows that, Test says so, and the connection has to be added again.
- The Log Store reads a connection when it is moved to that engine (#225, below).

## The Log Store on ClickHouse (#224)

`internal/logstore/clickhouse` is the Log Store engine on ClickHouse. It passes `logstoretest` and also implements `SourcePruner`. A Log Store is moved onto it from the Stores card (#225, below).

### Table design

One table, `log_lines`, in the connection's database. Numbered migrations are kept in `logstore_migrations`, and a newer schema than the binary knows is refused, as in the DuckDB engine.

- **`PARTITION BY toYYYYMMDD(time)`** with `time` a UTC `DateTime64(6)`. A partition is a UTC day, so `DropDay` is `DROP PARTITION`, `Days` and `Disk` read `system.parts`, and `CountDay` runs an exact `count()`.
- **`ORDER BY (time, id)`**, not the source-and-host-first key the ticket suggested. The Logs page asks for the newest lines first. With a time-first key the server reads the newest rows in order and stops once it has the page, and `ExportDay` streams a day in order without a server-side sort. A key led by source and host sorts every match. Measured on 5M generated lines (best of 3, ms, same indexes):

  | query | `(source, host, time, id)` | `(time, id)` |
  |---|---|---|
  | newest 100, no filter | 66 | 6 |
  | newest 100 with a common text | 83 | 8 |
  | newest 100, source and host | 6 | 19 |
  | Tail poll, 1000 new ids | 25 | 4 |
  | table size | 179 MiB | 153 MiB |

  Source and host filters lose a little on the time-first key, where each read scans two low-cardinality columns, and that is the only case it loses.
- **Columns.** Data Source, sender, host, app, unit and container are `LowCardinality(String)`. `fields` is `Map(String, String)`. `message` is `String CODEC(ZSTD(3))`. The map lookup also checks `mapContains`, because a map answers a missing key with an empty string.
- **Skip indexes.** `lowerUTF8(message)` has `ngrambf_v1(3, 32768, 2, 0)`: a Text search is `lowerUTF8(message) LIKE lowerUTF8(?)`, and `EXPLAIN` shows the index cutting the rare-text search from 617 granules to 100. `tokenbf_v1` and larger ngram filters pruned the same 100 granules and cost 3 to 6 times the index size, so the smallest filter stays. An index on `id` (`minmax`) lets Tail skip what it has seen, and blooms on `trace_id` and `span_id` serve Session. Index size is 8 MiB of the 153 MiB.
- **Write path.** `Append` is one `INSERT` per batch from the write queue (5,000 lines by default), never one per line, and it lifts `max_partitions_per_insert_block` so a batch may span any number of days.
- **Arrival ids** are a counter in the process, seeded from `max(id)` at open, and `committed` marks the last batch whose insert returned, as in the DuckDB engine.
- **One Flowmon per database, enforced.** Two writers would repeat arrival ids and drop each other's days. `Open` claims the database in `logstore_owner`, a `ReplacingMergeTree` with one row per instance: a random instance id, the server-clock time of its claim, and a heartbeat refreshed every 5 s. A row whose heartbeat is older than 15 s is dead, and a released one (written by `Close`) is dead at once. Of the live rows the earliest claim owns the database. A newcomer that isn't first keeps its own row fresh and waits up to 30 s for the first to die, so a restart after a crash gets in; otherwise `Open` fails with `ErrInUse`. An owner that stalls past 15 s and finds another instance first sets a flag, and `Append`, `DropDay`, `ImportDay` and `PruneSource` then fail with `ErrLostOwnership` rather than write. The claim is a protocol on a database with no transactions, not a lock: its window is the milliseconds between two inserts, and the heartbeat closes it. The import staging table is named per instance (`log_lines_import_<id>`), and the owner drops leftovers of dead instances at open.
- **Reads and writes use separate connection pools.** The shared pool of 4 let four slow reads starve an `Append`, which the Queue drops. Writes, drops, imports, deletes and the heartbeat use their own pool, so no number of reads can delay them. Every read also carries `max_execution_time=300` on the server, a backstop for the Keeper and the journal rebuild, which pass no deadline.
- **Migrations must be idempotent.** The version is recorded after a migration's statements, so a crash in between reruns them on the next `Open`. Every statement uses `IF NOT EXISTS` and the like.
- **Search** runs one query per day, newest day first, so a search cut short by its deadline keeps the newest days and a `Next` that goes on. **Tail** is one short query per poll, `id > cursor AND id <= committed`, and holds nothing open. **Facets** go a day at a time for the same reason.
- **ImportDay** fills a staging table (`CREATE TABLE ... AS log_lines`) in batches of 20,000 and swaps it in with `REPLACE PARTITION`, which is atomic, so a failed import leaves the old day alone. An empty import drops the partition.
- **PruneSource** goes through the days older than the cutoff, and for each counts the matching lines then runs a lightweight `DELETE ... IN PARTITION ID`. A delete costs one day's partition, and nothing holds `writeMu`, so Appends continue. On the 5M-line table, pruning 500,042 lines of one Data Source from 7 days took 0.75 s, and the worst of 34 concurrent Appends took 3.3 ms.
- **Times** are cut to microseconds before anything reads them (a time before 1970 with a sub-microsecond part would otherwise round into the next day). Times outside 1900 to 2299 are refused with `ErrInvalidLine`, because `DateTime64` can't hold them. A zero `Received` is stored as 1900-01-01 and read back as zero.

### Measurements

5,000,000 generated lines over 14 days, 5 Data Sources, 60 hosts, loaded in 5,000-line batches into both engines on one machine (DuckDB in a file, ClickHouse 25.8 in a local container). Median of 5 runs, warm, `Limit` 100 for Search:

| operation | DuckDB | ClickHouse |
|---|---|---|
| load, lines per second | 178,000 | 287,000 |
| disk used | 155 MiB | 164 MiB |
| Search: no filter | 19 ms | 8 ms |
| Search: source and host | 8 ms | 10 ms |
| Search: severity error or worse, 2 days | 11 ms | 7 ms |
| Search: text, rare (100 of 5M) | 159 ms | 183 ms |
| Search: text, common | 15 ms | 7 ms |
| Search: regex | 15 ms | 9 ms |
| Search: field | 12 ms | 12 ms |
| Count: no filter | 3 ms | 1 ms |
| Count: source and host | 12 ms | 6 ms |
| Count: text, rare | 119 ms | 13 ms |
| Count: text, common | 194 ms | 42 ms |
| Count: regex | 213 ms | 44 ms |
| Count: field | 171 ms | 27 ms |
| Count: 1 h buckets | 59 ms | 9 ms |
| Facets, five lists | 92 ms | 249 ms |
| Tail, newest 5,000 of a source | 375 ms | 113 ms |
| Tail poll, 1,000 new lines | 45 ms | 18 ms |

Count is 4 to 14 times faster on ClickHouse for anything that scans the message. Search is at parity: both stop after the page. The two slow spots are a rare-text Search, where ClickHouse pays two queries per day for 14 days (the search and the Scanned count), and Facets, which is 70 small queries. Both are round trips, not scanning, and both stay well under the query timeout. The numbers are one laptop and a loopback socket; a remote server adds a round trip to each query, which weighs most on those two.

### Consequences

- **Regex** patterns are run as `(?-s)` plus the pattern, so `.` doesn't match a newline, as in Go and DuckDB; `logstoretest` has a multi-line case.
- **Known difference in Text matching.** The ClickHouse engine lowercases with `lowerUTF8`, which maps `İ` to `i` plus a combining dot and a final `Σ` to `ς`. Go's `strings.ToLower`, which the suite's model uses, does neither. A Text search for `σας` therefore matches `ΣΑΣ` on ClickHouse but not in the model. It affects only characters with context-dependent or multi-character lowercase forms, and no server-side function matches Go's rules.
- Facets is five lists times the days in range, one query each, because each list drops its own filter. A server with a longer round trip pays for every one; a cut-short call still returns the newest days.
- ClickHouse refuses `DROP PARTITION` above `max_partition_size_to_drop` (50 GB by default). A day bigger than that needs the server setting raised, or retention and the disk budget fail with the server's error.
- A dropped day leaves `Disk` at once but the server deletes its files after a few minutes.
- Lightweight `DELETE` (source retention) masks rows and frees their space at the next merge.

## Flow Data on ClickHouse: the write path (#228)

`internal/flowdata/clickhouse` is the Flow Data engine on ClickHouse. It passes the write-path cases of `flowdatatest`: the day operations, the Sets, `Write`, Rollups and their `Compact`, the Domain Rollup and Top Remote IPs builders, `Reprocess`, retention and the disk cap. The reads are #229 to #234. Until they land every read returns `ErrNotImplemented` naming its ticket, and the suite cases that need one are skipped for ClickHouse in `conformance_test.go`, each with the ticket that turns it on. `FillDomains` (Domain Attribution of stored Flows) is an in-place update of raw Flows and is left to #231. The Flow Explorer reads (`Flows`, `Flow`, #229) are in `reads_flows.go`: the Flow ID is `flowdata.FlowKey`, shared by both engines so a link opens the same Flow, a page is a `count()` and a sorted `LIMIT` query run side by side with every key column as the tiebreak, and a Remote IP network filter is `isIPAddressInRange`. A week of 3M generated Flows answers each filter in 30 to 60 ms (a Flow in 3 ms), against 15 to 50 ms on DuckDB; the table needed no skip index. Nothing selects the engine yet; #235 does.

### Table design

Every `flowdata.Table` is one ClickHouse table, `PARTITION BY toYYYYMMDD(<time column>)`, so a day is a partition and the day operations are partition operations: `ExportDay` reads one (`_partition_id = ?`), `DropDay` is `DROP PARTITION`, `Days` and `Size` read `system.parts`, and `ReplaceDay` is `REPLACE PARTITION` from a per-instance staging table (`stg_<instance>_<table>`), which is atomic: readers see the old day or the new one, a stream that fails leaves the old day, and a crash leaves a staging table that the owner drops at the next start.

| table | engine | `ORDER BY` | notes |
|---|---|---|---|
| `flows` | `MergeTree` | `end_ts` | the day of a Flow is the day it ends in, as in DuckDB |
| `dns` | `MergeTree` | `source, time` | `LatestDNS` asks for a source's newest query |
| `rollup_minute`, `rollup_hour` | `SummingMergeTree` | the whole Rollup key (bucket first) | bytes, packets, Flows and estimates are summed on merge |
| `domain_minute`, `domain_hour`, `iface_minute`, `iface_hour` | `SummingMergeTree` | their keys | as above |
| `top_remote_hour`, `top_remote_day` | `MergeTree` | `period, exporter, local_host, remote_ip` | a period is rebuilt by swapping its day's partition |
| `health_minute` | `MergeTree` | `bucket, source, metric` | a second poll in a minute is dropped, as in DuckDB |
| `health_hour`, `snmp_hours` | `AggregatingMergeTree` | their keys | `SimpleAggregateFunction` sum, min and max: total, count, lowest and highest; octets add and `complete` is the minimum |
| `asn_owners`, `first_seen`, `markers` | `ReplacingMergeTree`, `AggregatingMergeTree`, `ReplacingMergeTree` | their keys | the Sets: latest name wins, earliest first and latest last time, latest value |

- **Hour tables are day partitions too**, not month ones, so `ReplaceDay` is one `REPLACE PARTITION` for every table. `Days` and `DropDay` keep the DuckDB meaning: a month of hour tables is one unit, so `Days` lists every day of a month that has rows and a day drops nothing until the month's last day, which drops the month.
- **Partial rows.** `Write` adds one row per key per batch to a summing table, as the DuckDB engine adds partial rows. `ExportDay` and `CountDay` group by the key and combine (`sum`, `min`, `max`), so they are exact at any time, before the server has merged anything. Future reads must do the same.
- **First-seen** keeps `first_seen` and `last_seen` as `min` and `max` columns of an `AggregatingMergeTree`, so a recorded first time can only move earlier and a last time later, and `RecordSeen` never reads before it writes. `ReplacingMergeTree` would keep the newest row, and `argMin` per row needs the old value; neither fits. `SeenOf` and `UnseenOf` group by the key, so rows the server has not merged yet are combined exactly. `ObserveSeen` reads Rollups (or Domain Rollups, or raw Flows for inbound ports) with the Device state as `if` and `transform` expressions over `local_mac`.
- **`Compact`** asks the server to merge, with a plain `OPTIMIZE`, the partitions of summing tables that have been quiet for 10 minutes. It never uses `FINAL` and never touches a partition still being written. Both merge the whole partition: on the benchmark's busiest day, `OPTIMIZE ... FINAL` took 11 s for 16M Rollup rows every time it ran, and a plain `OPTIMIZE` 3 to 6 s, which cut ingest from 117,000 to 20,000 Flows per second when run every 10 minutes of Flow time. Left to the server's background merges, the cost is 0.
- **Top Remote IPs** are built with one `INSERT ... SELECT` from raw Flows (window functions for the top 50 by bytes and by Flow count, the rest summed into the `''` row) into the staging table, together with the day's other periods, then swapped in. What has been built, and what late Flows have made stale, is kept in `top_remote_built` and in memory, and a restart reloads it and marks periods that Flows received after their build overlap.
- **Domain Rollups** are counted in Go from the Flows received since the last build (`markers`: `domain_rollups_built`), as in DuckDB, using the same `rollup.Contributions`. `RebuildDomainRollups` after a reprocess is a lightweight `DELETE` of the Exporter's rows from the window, then a recount, under the lock the builder takes.
- **Reprocessing** is the engine-independent `flowdata.Reprocess` over the day operations: each raw day and each Rollup day is a `ReplaceDay`.
- **Retention and the disk cap** are `flowdata.ApplyRetention` and `flowdata.Cap` over `Days`, `DropDay` and `Size` (the bytes of active parts, which a dropped partition leaves at once). A raw day's daily Top Remote IPs list is built before the day is dropped, as in DuckDB, so nothing that can't be rebuilt is lost.
- **Ingest** is `Write`: one insert of the batch's raw Flows, then one of minute and one of hour Rollup rows, however many days the batch spans (`max_partitions_per_insert_block` is lifted). ClickHouse has no transaction across the three, so each carries `insert_deduplication_token = <batch id>/<table>` and the `flows` and `rollup_*` tables (and the Domain Rollup tables) keep `non_replicated_deduplication_window = 1000`. A failed insert is retried four times with doubling backoff (250 ms first) inside the caller's deadline, and the server drops a block it already stored, so a lost answer or a server restart between the inserts neither counts a batch twice nor leaves it half written. What remains is a crash of the Flowmon process between two of the inserts, which leaves raw Flows without all their Rollups (`ApplyRetention` and the disk cap don't wait for them). Reprocessing rebuilds Rollups from raw Flows. A token must name one batch and one table: reusing it for other rows drops them. An insert with no token (`ImportDay`, which must add) is sent with `insert_deduplicate=0`, because without one the server compares the block's content with its last 1000 inserts and drops a match, and a lightweight `DELETE` doesn't clear that log. A rebuild of Domain Rollups after a reprocess sends a random token per call (`rebuild/<random>/<hour>/<table>`), so its own retries are safe and a second rebuild of the same rows is not mistaken for the first. The same gap exists in the DuckDB engine, whose `Write` uses separate appenders with no transaction.
- **Ingest and replacing a day don't race.** `REPLACE PARTITION` discards what was inserted into a day after the staging table began reading it, and a Reprocess of today runs for minutes. Every writer (`Write`, `WriteDNS`, `WriteInterfaceSamples`, `WriteHealth`, `AddSNMPDelta`, `ImportDay`, the Domain Rollup builder) holds the (table, day) pairs it touches shared, and `ReplaceDay` and the Top Remote IPs builds hold their pair exclusively across the stream and the swap. `DropDay` takes the same exclusive hold, so a retention drop and a replace of one day are serialised. A write to another day goes on; a write to the day waits, as it waits for DuckDB's file lock, and the wait ends with the caller's context (the lock is a weighted semaphore), so ingest's 30 s deadline can't pass unnoticed behind a long replace. `flowdatatest` has a case that writes from another goroutine during a Reprocess.
- **The Domain Rollup builder is idempotent per chunk.** Its minute insert, hour insert and marker write are three requests, so the inserts carry tokens made of the chunk's bounds (`domains/<from>/<to>/<table>`) and a chunk run again after a failure adds nothing twice. `RebuildDomainRollups` walks the window an hour of Flows at a time, as the builder does, so a week is never in memory at once, and binds the Exporter as a parameter.
- **FillDomains (#231) is a mutation with a `Join` table.** `flows` has no row id, so an in-place update finds rows by what they hold. Options considered: a lightweight `UPDATE` (needs ClickHouse 25.7, an experimental setting and table settings at creation; the minimum is 24.8), a side table of names (every Flow read then joins it), and `ALTER TABLE flows UPDATE domain = joinGet(...) WHERE domain = '' AND end_ts >= since`, with a scratch `Join` table of (`local_host`, `peer`, `start_ts`) to name. FillDomains groups the unnamed Flows of the window by that key, asks for a name per group, fills the scratch table, runs the mutation with `mutations_sync = 2`, and truncates the table. A call has a 50 s deadline (`max_execution_time` does not limit the wait for a mutation), and a failed or timed-out call kills its mutation before its scratch table goes. Open kills every fill mutation left by an earlier run before it drops the old scratch tables: a mutation whose table is gone fails for good, and every later mutation of the same parts waits behind it, so without this FillDomains and the Domain Rollup builder in its loop would hang. Calls run one at a time, since they share the scratch table. `domain` is not in the sorting key, so a mutation rewrites only that column. It is created for every part of `flows` across the whole raw retention, not only the parts with a matching row (`IN PARTITION` does not narrow it on 25.8); a part with no match is hard-linked, not rewritten, and costs milliseconds, which is fine at once a minute. Measured on a 3M-Flow day (5 parts) with a minute of new Flows (2,100, 10% unnamed) stored and filled every minute for 20 minutes, on the shared test server: median 21 ms per call, 17 ms minimum; two calls in 20 took about 1 s, when a background merge of the day's recent parts held the part the mutation had to wait for. A mutation of a part with no match took 14 ms, one of a 500k-row part 33 ms. That is cheap enough at once a minute, so the third option stands and migration 1 is unchanged. In the week comparison (3M Flows, loaded and compacted just before) the first call took 1.4 s against DuckDB's 50 ms for 203 Flows; that is the slow case above (merges still running after the load, not measured further), and the steady state is the 21 ms. It works on 24.8.
- **Async inserts are not used.** Batches are 5,000 Flows. Measured on 200,000 Flows into the Flow table: synchronous inserts of 5,000 rows 388,000 rows/s, synchronous inserts of 100 rows 49,000 rows/s, `async_insert=1` with waiting 1,700 rows/s for 100-row inserts (each waits for the 200 ms flush) and 71,000 rows/s for 5,000-row ones. They only hurt.
- **One Flowmon per database, enforced**, as for the Log Store, with the same code (`chconn.Owner`, in `internal/storeengine/clickhouse`, now shared by both engines; the table is `flowdata_owner`). The engine keeps the Top Remote IPs build state and the ASN Owner names in memory. Migrations (`flowdata_migrations`) also share `chconn.Migrate`. Migration 1 is frozen as `migration1.sql`, and a test fails when `specs` no longer match it, so a change to a table has to be a new migration. Reads and writes use separate connection pools, and every read carries `max_execution_time`.
- **Nullable columns** (`local_host`, `peer`, post-NAT addresses, which are `NULL` on transit Flows) are `Nullable(String)`; they are not in the sorting key, because ClickHouse refuses nullable keys unless `allow_nullable_key` is set.

### Layout measurements

One day of 6,000,000 generated Flows, loaded in 5,000-Flow inserts, then `OPTIMIZE FINAL`, best of 4 runs, ClickHouse 25.8 in a local container. Queries are over the one day.

| layout | size | bytes per Flow | one host, one hour | newest 100 of a host | newest 100, no filter | newest 100 of a Peer |
|---|---|---|---|---|---|---|
| `String`, default codecs, `(exporter, end_ts)` | 430 MB | 71.7 | 4 ms | 111 ms | not run | not run |
| `LowCardinality`, `end_ts` delta, `(exporter, end_ts)` | 361 MB | 60.1 | 4 ms | 100 ms | not run | not run |
| the same, `(exporter, local_host, end_ts)` | 358 MB | 59.7 | 2 ms | 12 ms | not run | not run |
| **all four times delta-coded, addresses ZSTD(1), `(end_ts)`** | **311 MB** | **51.9** | **4 ms** | **12 ms** | **3 ms** | **42 ms** |
| the same, `(exporter, local_host, end_ts)` | 297 MB | 49.5 | 2 ms | 14 ms | 112 ms | 111 ms |
| the same, `(exporter, end_ts)` | 311 MB | 51.9 | 3 ms | 125 ms | 115 ms | 113 ms |

`ORDER BY (end_ts)` is chosen. The Flow Explorer's first view is the newest Flows with no filter, which a time-ordered table reads in 3 ms and the host-first key sorts for 112 ms, and a host filter is still 12 ms because the day's rows are in time order and the host is a low-cardinality column. The host-first key saves 4 % of the size and 2 ms on a host-hour query, and costs 100 ms on every unfiltered page. Delta-coding the four time columns and ZSTD on the address columns saves 28 % against plain columns. The top-10 queries (8 ms by ASN, about 50 ms by Peer) were the same in every layout, and the day's Peer column is the biggest (35 MB). The read tickets may add skip indexes; the table is theirs to tune.

### Benchmark

60,000,000 generated Flows, a week of a home network: 7 days of 8.57 million, a diurnal curve (the busiest hour is 2.1 times the average), 58 Local Hosts with a few busy ones, 2,000 ASNs, 100,000 distinct Remote IPs (IPv6 documentation addresses) plus 768 IPv4 documentation ones, mostly TCP to port 443, 45 % Outbound, 47 % Inbound, 7 % Internal, 1 % Transit. The generator is a throwaway program, not in the repository. One Flowmon process wrote through `Store.Write` in batches of 5,000, as the ingest pipeline does, with the maintenance job's work (`Compact`, `BuildTopRemote`, `BuildDomainRollups`) run every simulated hour, on one machine with ClickHouse in a local container.

| measurement | result |
|---|---|
| Flows ingested | 60,000,000 in 11 min 18 s |
| rate, wall clock, with the maintenance | **88,500 Flows per second** |
| rate, in `Write` | 117,000 Flows per second |
| maintenance | Top Remote IPs 28 s, Domain Rollups 2 min 18 s over 168 runs, `Compact` 0 s |
| disk | 6.0 GiB: raw Flows 2.89 GiB (8.4 GiB uncompressed), minute Rollups 2.32 GiB (111M rows), hour Rollups 0.64 GiB (44M rows), the rest under 70 MiB |
| reprocess one day (8.57M Flows) in that store | 3 min 24 s |
| the same day of Flows into DuckDB, for comparison | 8.57M Flows in 2 min 27 s (58,000 per second, half of ClickHouse's 104,000 for the same day) |
| reprocess that day in DuckDB | 39 min 33 s, against 3 min 24 s on ClickHouse |

These numbers were measured before the deduplication tokens and the day locks went in; they add a setting to each insert and a few lock operations per batch, and were not measured again at this scale. A week of such a network arrives at 99 Flows per second on average and about 210 in the busiest hour, so `Write` has more than 500 times the headroom of the peak, and a week replays in 11 minutes. Two things bound the rate. The raw insert alone ran 388,000 Flows per second, so the server is not what limits `Write`: each Flow also becomes about three Rollup rows (1.85 minute and 0.73 hour rows per Flow in this data) that the process works out and encodes, and one goroutine does that, with the encoding and the garbage collector taking most of the profile. And the maintenance costs 24 % of the wall clock because it ran every simulated hour while the replay ran 900 times faster than real time. The Rollup tables hold 1.9 rows per Flow here because the generator's 2,000 ASNs and 14 ports spread each minute's Flows over many keys; a real home network has fewer, so this is the pessimistic case.

### Reprocessing gives the same Rollups on both engines

One day of the generated Flows (500,000, from the same generator) was written to both engines, compacted, and reprocessed from that day with a classifier that rewrites each Peer's country and ASN. The raw Flows and the minute and hour Rollups of that day and of the days around it were then exported with `ExportDay` and compared: same row counts (878,702 minute and 398,309 hour Rollup rows, 500,000 raw Flows), the same keys, and every sum equal to within a relative difference of 4.3e-16, which is the order two sums in different order differ by. Reprocessing took 2 min 47 s on DuckDB and 10 s on ClickHouse. The run that reprocessed 8.57M Flows ran out of memory in the benchmark program, not in an engine: `flowdata.Reprocess` keeps a day's Rollup rows in a map until the day is complete, which for this data is 16 million entries. It is the same code for both engines and sets how many distinct Rollup keys a day may have, not how many Flows. Larger runs above were measured once, before the memory limits of this work; the parity run is the repeatable one (`flowdatatest`'s `ReprocessRewritesOneExportersDays` asserts the same on a small day in CI).

Reprocessing also exposed a limit of the engine: a stream that yields a whole day in one batch made a 3 GB server refuse one insert of 1.9M Rollup rows (code 241). `ImportDay` and `ReplaceDay` now insert in chunks of 50,000 rows.

### Consequences

- The ticket's own table layout (ordered by the common filters) became `ORDER BY (end_ts)` for raw Flows. The host and Peer filters are served by low-cardinality columns scanned in time order; if #229 to #232 find a query this makes slow they may add a projection or a skip index without a data move, because indexes and projections can be added to a table that has data.
- A day of raw Flows is about 311 MB per 6 million, 52 bytes per Flow. `DROP PARTITION` refuses above `max_partition_size_to_drop` (50 GB), which a day of this size never reaches.
- Rollup partitions are written by many small inserts and merged by the server. A read right after a write sums the parts that exist; a busy install may see a few dozen parts per day partition between merges (the benchmark ended with 57 parts in 7 raw Flow partitions and 68 in 8 minute Rollup partitions), and the read tickets should expect that.
- `Size` counts the Flow Data tables only, so the Log Store may share the database.

## Moving a store between engines (#225)

`internal/storemove` moves any store that has day operations; the Log Store uses it first and Flow Data follows in #235 with no change to the mover. A store is described to it as a `Subject` (open an engine, copy a day, start writing to a second engine, switch) over `Side`s that have `Days`, `CountDay` and `DropDay`.

- **The Router is the Engine everyone holds.** `logstore.Router` serves every operation from the active engine, so the switch changes all readers and writers at once, and `Queue`, the Keeper and the HTTP routes never get a new Engine. During a move `Append` also writes to the new engine; a failed write there is logged and does not fail the append, because the line is safe in the old engine and the final check finds the day.
- **Which engine serves a store is kept in state** (migration 33, `store_moves` and `store_move_days`): the engine in use, the engine being moved to, whether the move is paused, the engine that holds the old copy, and the days already copied. Engines are a connection's ID, or `duckdb` for the built-in one. At start the active engine is opened first; a move that was going on resumes, and one whose new engine is down waits and retries. If the active external engine can't be opened at start, the Log Store is unavailable and Flowmon retries the open every 30 seconds.
- **Writes to the active engine never wait for a copy.** `ImportDay` replaces a day all at once, so a line written to the new engine during the copy would be wiped, and most lines are for today. So `Router.copyDay` cuts the day: between two Appends it counts the day on the old engine (n0) and from then on keeps every batch for the new engine instead of writing it, after writing it to the old engine as usual. The export is read after the cut, so it holds the n0 lines plus a whole number of the kept batches (an Append is one atomic write per day and they follow one another). `ImportDay`'s count minus n0 says how many kept batches the export already holds; the rest are written to the new engine in order, in big writes, with a short tail written under the append lock so nothing slips in after it. Lines waiting for the new engine are capped at 500,000, and rounds of writes empty them once the day is in, so what counts is the wait, not all that arrived. If the count doesn't land on a batch, or more than that waits, the copy fails and starts again. The copy's writes follow the mover's context, so Cancel and Close don't wait out a slow engine. During a copy the new engine is busy importing, so retention's `DropDay` and `PruneSource` skip it and the count check finds the days they left. Nothing is lost or doubled.
- **A new engine that goes dark can't slow the old one.** A write to it has a 2 s limit, and after a failure the engine is left alone for 30 s. The lines are in the old engine, and the final count check finds the gap and copies the day again.
- **Only the final check holds writes.** A `Gate` stops every write for the moment the mover counts every day on both engines and switches; that is counts only.
- **A half-copied day needs no cleanup.** `ImportDay` is all at once or not at all, so a copy interrupted by a crash leaves the new engine's old content of that day, and the next run replaces it.
- **The switch checks everything under a hold on all writes**: `CountDay` of every day either engine holds, on both. A day that differs (a write to the new engine failed, a day was dropped on one side only) is copied again, and only when every day matches are the state saved and reads switched. Retention during a move drops days on both engines.
- **Moving back reuses the old copy.** The mover never trusts what is already on the target: every day is copied over it, and a day only the target holds is emptied. Starting a move while an old copy is on a third engine is refused.
- **Cancel move** stops copying, stops dual writes, closes the new engine and forgets the progress; the store stays where it was. It works while the new engine is down, so a dead server can't leave a store stuck. What was copied stays on the new engine until a move to it copies over it or someone deletes it there. A connection can't be removed while a move opens, uses or has been going to it: `Delete` asks again after deleting and puts the row back if a move started using it meanwhile, and `Start` asks whether the connection still exists after it opened it.
- **A saved connection a store uses outlives the environment setting its engine.** `Connections.Values` opens a saved connection whether or not `FLOWMON_<ENGINE>_*` is set, so a Log Store moved to it comes up after the admin adds the variables. The list ignores saved connections of an env-set engine as before, except one a store uses, which shows so it can be moved away from. Adding a connection is still refused while the environment sets the engine.
- **A Search or Tail cursor from before a switch is refused.** Cursors are an engine's own ids, so the Router prefixes them with the engine and the number of switches. After a switch an old cursor fails with `ErrStaleCursor` (a bad cursor, so the API answers 400). The tail stream sends a `reset` event and the Logs page starts the tail again instead of replaying or skipping lines.
- **Delete the old copy** drops every day on the old engine. A dropped DuckDB day frees its space at once, because each `DropDay` checkpoints, so the file shrinks to its empty size. Nothing else deletes an old copy, and a connection that holds one, or that a move uses, can't be removed.
- **DuckDB connections settle before they close.** A query cancelled by its context is interrupted inside DuckDB; closing the connection straight after leaves the instance cache spinning forever on the next open of the same file in the same process, which a move away and back does. Running one plain query before the close clears it (`settleConn`).
- **Interface and SNMP reads group by the key.** `iface_minute`, `iface_hour`, `health_hour` and `snmp_hours` hold partial rows until a merge, so each read in `reads_interfaces.go` sums per bucket instead of using `FINAL`. `InterfacePeaks` cuts its step buckets from Monday 2000-01-03, as DuckDB's `time_bucket` does, so a step that doesn't divide a week gives the same buckets on both engines.
- **Interface Counters and Device Health inserts carry a deduplication token.** Migration 2 turns the window on for `iface_minute`, `iface_hour`, `health_minute` and `health_hour`. `WriteHealth` inserts the hour, then the minute, with tokens keyed on (source, minute); a minute row that exists means its hour does too. `WriteInterfaceSamples` tokens its inserts by the samples' source, interface and time. When a write fails, the SNMP source sends the same samples again before its next poll's, up to 3 times, then drops them and says so. The token makes the resend add only the half that was missing. DuckDB writes both granularities in one transaction, so a failed write leaves nothing.


## Flow Data on ClickHouse: Device, Local Host and Remote IP reads (#232)

`HostAddresses`, `HostTraffic`, `HostDetail`, `BusyMACs`, `TopRemoteIPs` and `RemoteIP` (`reads_hosts.go`, `reads_remote.go`).

- **Rollups are read with sums, never `FINAL`.** Every figure is a `sum` over the Rollup rows that match, so unmerged partial rows add up to the same answer. `HostDetail` is one scan with `GROUPING SETS` (address, port, Local Peer, country, ASN, remote and internal totals) and `grouping()` to tell the sets apart, as the DuckDB engine does. `HostTraffic` buckets with `toStartOfInterval`.
- **Device and Host names stay out of ClickHouse.** A Device's addresses are the `local_host` values of its `local_mac` rows (`IN` the MAC and its merged MACs), and host groups are applied in Go with `flowdata.LongestGroup` and `GroupTopHosts`, shared with the DuckDB engine.
- **Top Remote IPs** read `top_remote_hour` or `top_remote_day` up to the newest built period and raw Flows for the rest, with the same share-of-window arithmetic as the build. Totals, "other" and the count come from window functions over the one row per Remote IP.
- **Ties are ordered** (address, port, country, ASN) where the DuckDB engine leaves them open, so a page doesn't reshuffle.
- **Long address lists.** The driver writes bound values into the query text, and a Host Label on a prefix can mean thousands of rotating IPv6 addresses (HostDetail, HostTraffic, Top Remote IPs and the Flow Explorer's `?host=` take that list). Reads therefore carry `max_query_size` of 64 MiB instead of the server's 256 KiB. The list is the caller's (`HostAddresses` returns it), so it can't be turned into a server-side subquery for Top Remote IPs and Flows; one setting covers every read. `HostGroupOfThousandsOfAddresses` runs 8,000 addresses through all five reads on both engines.

## Flow Data on ClickHouse: Overview, Top and bandwidth reads (#230)

- **Reads only sum.** Rollup tables hold one row per key per write batch until the server merges them, so `Top`, `Bandwidth` and `MinuteTraffic` use `sum`/`sumIf`/`max` over the rows and never `FINAL`. The answer is the same before and after a merge (a test checks both).
- **Raw Bandwidth** spreads each Flow over the buckets it spans with `arrayJoin(range(n))` and integer microsecond arithmetic, so it needs no DuckDB `generate_series`. Rollup Bandwidth buckets with `toStartOfInterval` in milliseconds, which keeps a `DateTime64` (a second-based interval returns a 32-bit `DateTime`).
- **Top Devices** groups the Rollup by address and MAC first (a few thousand rows) and reads the Rollup once, decides which addresses had exactly one MAC with a window over that small set, then ranks. A Device's current address is the one with the newest bucket, and on a tie the greatest address compared as a string, the same on both engines (`argMax` over `(bucket, address)`).
- **UsageNow shows a Device's smallest address** (as a string) among those it used in the window, where Top Devices shows the most recent. Its sums carry no time, and a 5 minute window rarely has two addresses for one Device, so recency would cost a second column for no visible gain. It sorts its sums before ranking, so the answer doesn't depend on row order, and ties in rank fall back to address and then MAC.
- **Shared logic moved to `flowdata`**: host groups (`HostKey`, `GroupTopHosts`), the Bandwidth plan and `Add`, the Top normalisation, and the UsageNow ranking, so the two engines differ only in the SQL that reads rows.
