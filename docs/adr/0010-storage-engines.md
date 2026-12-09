# Storage engines: a registry, connections in state, and ClickHouse

Status: accepted (2026-12-09). Part of epic #213; ticket #223. The epic's text calls this ADR 0009, but 0009 was taken by the Flow Data split (#247), so this is 0010. It builds on ADR 0008 (the Log Store) and ADR 0009 (Flow Data and state).

Large installs can keep logs and flow data in an external ClickHouse. This ADR covers what every later ticket relies on: how an engine is described, where its connection lives, and which server versions are supported. It moves no data.

## Decisions

- **An engine registers itself.** `internal/storeengine` holds `Engine`: a name (`clickhouse`, what `/api/status` reports), a label, its connection `Field`s (key, label, type, default, help, and whether the value is secret) and a `Ping`. `main` builds one `Registry` from the engine packages. The settings card is built from that list, so a new engine is a package plus one line in `main`, with no frontend work. The built-in DuckDB isn't in the registry because it needs no connection.
- **Ping checks four things and answers in words.** It reports one `Outcome`: `ok`, `unreachable`, `wrong-login`, `missing-right`, `too-old` or `failed`, each with a message a person can act on. ClickHouse's Ping connects, signs in, reads `version()`, then proves the rights by creating a scratch table in the target database, inserting, reading and dropping it, naming the first right that is missing. If the database doesn't exist it creates it. Creating it needs a right that a user working only inside an existing database may lack, so it looks first.
- **Connections live in state.** The Flow Store's local DuckDB file has a `storage_connections` table (state migration 31). They are known at start, before anything connects, and collection never depends on them (ADR 0001). Secret fields are sealed one by one with `internal/secret`, as Data Source and Channel secrets are. Nothing sends a secret to the browser: the list says which are set, and Test with a saved or environment connection fills empty secrets from the stored ones, but only while host, port, user and TLS are unchanged: a field marked `Endpoint` that differs from the stored value makes the request fail on the secret until it is typed again, so a stored secret never goes to another endpoint (the same rule as Data Sources).
- **The environment wins.** `FLOWMON_<ENGINE>_<FIELD>` (`FLOWMON_CLICKHOUSE_HOST`, and so on; a secret also reads `_FILE`) defines a connection with the engine's name as its id. While any is set, saved connections of that engine are ignored and the page can't add one, and the page shows it as read-only. Wrong values stop the start with a configuration error naming the variable.
- **Settings are checked once, in `Engine.Resolve`**: required fields, whole numbers within a field's `Min` and `Max` (a port is 1 to 65535, with no leading `+`), booleans, and a field's own `Check` (the ClickHouse database name). The same check runs for Add, Test and the environment variables, so a bad `FLOWMON_CLICKHOUSE_*` value stops the start with the variable named.
- **The client is `clickhouse-go/v2`, native protocol.** It is pure Go, so the arm64 build is unaffected. The port is the native one (9000, 9440 with TLS), not HTTP's 8123.
- **Minimum ClickHouse is 24.8**, a long-term support release. CI runs 25.8, the current LTS. Later tickets may rely on what 24.8 has. Raising the minimum is a new ADR, because it strands installs.
- **Tests get a real server and their own database.** `clickhousetest.NewDatabase(t)` makes `flowmon_test_<random>` on the server named by `FLOWMON_TEST_CLICKHOUSE_ADDR`, `_USER` and `_PASSWORD`, and drops it afterwards. Without the address the test skips. CI sets it, runs a ClickHouse service container and checks that it answers `SELECT 1`. A test of the too-old answer uses a second, older server at `FLOWMON_TEST_CLICKHOUSE_OLD_ADDR` and skips without it.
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
- Nothing reads a connection yet. A store moves to an engine in #225.

## The Log Store on ClickHouse (#224)

`internal/logstore/clickhouse` is the Log Store engine on ClickHouse. It passes `logstoretest` and also implements `SourcePruner`. Nothing selects it yet; #225 does.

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
- **Arrival ids** are a counter in the process, seeded from `max(id)` at open, and `committed` marks the last batch whose insert returned, as in the DuckDB engine. One Flowmon per database.
- **Search** runs one query per day, newest day first, so a search cut short by its deadline keeps the newest days and a `Next` that goes on. **Tail** is one short query per poll, `id > cursor AND id <= committed`, and holds nothing open. **Facets** go a day at a time for the same reason.
- **ImportDay** fills a staging table (`CREATE TABLE ... AS log_lines`) in batches of 20,000 and swaps it in with `REPLACE PARTITION`, which is atomic, so a failed import leaves the old day alone. An empty import drops the partition.
- **PruneSource** counts the lines, then runs a lightweight `DELETE`.
- **Times** outside 1900 to 2299 are refused with `ErrInvalidLine`, because `DateTime64` can't hold them. A zero `Received` is stored as 1900-01-01 and read back as zero.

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

- ClickHouse refuses `DROP PARTITION` above `max_partition_size_to_drop` (50 GB by default). A day bigger than that needs the server setting raised, or retention and the disk budget fail with the server's error.
- A dropped day leaves `Disk` at once but the server deletes its files after a few minutes.
- Lightweight `DELETE` (source retention) masks rows and frees their space at the next merge.
