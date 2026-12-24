# Running Flowmon with ClickHouse

Flowmon keeps raw Flows, Rollups and logs in the built-in DuckDB unless you connect ClickHouse and move a store to it. This guide says when that is worth doing, how to run both side by side, and how to move Flow Data (the Flow Store's bulk data) there and back without a gap. Settings and state (Exporters, Devices, Data Sources, Host Labels, notification rules) always stay in `/data`.

## When ClickHouse is worth it

Stay on DuckDB unless one of these is true:

- Flows arrive faster than about 1,000 a second for long stretches, or you keep weeks of raw Flows at that rate. A 100 Flows a second network is 8.6 million Flows a day and DuckDB copes.
- Reprocessing an Exporter's days takes too long. One generated day of 8.6 million Flows took 3 minutes on ClickHouse. DuckDB needed about 40 minutes in an older version; it is much faster since, but was not measured again at that size.
- You want the data on a separate machine or disk from Flowmon, or already run ClickHouse.

ClickHouse adds a server to run, upgrade and back up. Flowmon needs ClickHouse 24.8 or newer.

## A compose.yaml with ClickHouse

This file is not tested end to end; check it against your versions before you rely on it.

```yaml
services:
  clickhouse:
    image: clickhouse/clickhouse-server:25.8
    restart: unless-stopped
    ports:
      - "127.0.0.1:9000:9000"   # the native port, published on the host's loopback only
    volumes:
      - clickhouse-data:/var/lib/clickhouse
      - ./clickhouse-users.xml:/etc/clickhouse-server/users.d/flowmon.xml:ro
    ulimits:
      nofile: { soft: 262144, hard: 262144 }
  flowmon:
    image: ghcr.io/jkop-xyz/flowmon:latest
    network_mode: host
    restart: unless-stopped
    stop_grace_period: 45s
    depends_on: [clickhouse]
    volumes:
      - flowmon-data:/data
    secrets: [clickhouse_password]
    environment:
      FLOWMON_CLICKHOUSE_HOST: 127.0.0.1
      FLOWMON_CLICKHOUSE_DATABASE: flowmon
      FLOWMON_CLICKHOUSE_USER: flowmon
      FLOWMON_CLICKHOUSE_PASSWORD_FILE: /run/secrets/clickhouse_password
volumes:
  clickhouse-data:
  flowmon-data:
secrets:
  clickhouse_password:
    file: ./clickhouse_password.txt   # the password, alone in the file
```

Flowmon uses host networking (see [the deploy guide](deploy.md)), so it reaches ClickHouse on the host's `127.0.0.1`. ClickHouse itself runs on the bridge network and sees Flowmon's connection arrive from the bridge's gateway, not from `127.0.0.1`, which is why the user below is allowed from any address: the published port is bound to the host's loopback, so only the host reaches it. Setting `FLOWMON_CLICKHOUSE_*` only makes the connection; nothing moves until you press **Move** (below). You can add the connection in Settings → Storage → Storage engines instead.

## Users and rights

Give Flowmon its own database and user. The user needs `CREATE TABLE`, `INSERT`, `SELECT`, `ALTER` (partition swaps, deletes and mutations), `OPTIMIZE`, `TRUNCATE` and `DROP` on that database, and `CREATE DATABASE` if the database doesn't exist yet. The user also needs `SELECT` on three `system` tables: `parts` (what a day holds), `mutations` (deletes that wait) and `processes` (Flowmon's own statements that still run). **Test** checks each right and names the first one that is missing. `clickhouse-users.xml`:

```xml
<clickhouse><users><flowmon>
  <password_sha256_hex>REPLACE_WITH_SHA256_OF_THE_PASSWORD</password_sha256_hex>
  <networks><ip>::/0</ip></networks>
  <profile>default</profile><quota>default</quota>
  <access_management>0</access_management>
  <grants>
    <query>GRANT CREATE DATABASE, CREATE TABLE, INSERT, SELECT, ALTER, OPTIMIZE, TRUNCATE, DROP ON flowmon.* TO flowmon</query>
    <query>GRANT SELECT ON system.parts TO flowmon</query>
    <query>GRANT SELECT ON system.mutations TO flowmon</query>
    <query>GRANT SELECT ON system.processes TO flowmon</query>
  </grants>
</flowmon></users></clickhouse>
```

Older versions, up to 2.8.0, needed neither `system.processes` nor, for the Log Store, `system.mutations`. When you update from one of them, add the missing grants first. Without them Flowmon starts but can't open the store. Its own log gives the `GRANT` to run, and so does **Test**. It tries again every 30 seconds, so it goes on by itself once the right is there. Flows wait in memory meanwhile, up to 100,000 of them.

Only one Flowmon may use a database: a second one is refused. The Log Store can share the database.

## Limits on the server

Flowmon opens up to 31 connections for the Flow Store and 14 for the Log Store, 45 when ClickHouse holds both. Most of them are idle except during a move. A move back to DuckDB reads up to 13 tables at once while pages and inserts go on, so allow the user at least 30 queries at a time. Fewer than about 15 in `max_concurrent_queries_for_user` makes that move fail. A server with its defaults allows far more.

If the user's profile sets `max_execution_time`, it applies to merges, builds and exports too. A move or a build of a busy day can need more than a few minutes, so leave the setting at 0 (the default) or give it hours. A cap below 300 seconds makes ClickHouse refuse the pages' reads.

## TLS

Turn on `FLOWMON_CLICKHOUSE_TLS=true` (Settings has the same switch) and use the server's secure native port, `9440` by default. Flowmon checks the server's certificate against the system roots; for a private CA, add it to the image's trust store. `FLOWMON_CLICKHOUSE_TLS_SKIP_VERIFY=true` skips the check and should only be a stop-gap. Don't expose port 9000 beyond the host without TLS.

## When ClickHouse goes away

**The Log Store.** Lines that arrive while the server restarts, can't be reached or refuses them wait in Flowmon's memory, up to 100,000 lines or about 128 MiB, and are stored when it is back. After that log senders are told to keep theirs. Stopping Flowmon meanwhile loses what waits. [Logs](logs.md#when-the-log-store-is-down) has the details.

**Upkeep.** Merges, builds, deletes, a Reprocess and a move may each have statements that run for minutes or hours. Flowmon waits for them as long as the server answers its heartbeat, a small insert every 5 seconds. When the server hasn't answered one for a minute, they fail. A server that answers but keeps a delete waiting, which ClickHouse does without an error when its disk has less free than the largest part of the day, doesn't stop the rest: retention gives up on the delete after a minute and goes on with the disk budget, a Reprocess after 10 minutes, and a merge after an hour. A move, the builds and the merges try again by themselves; a Reprocess has to be started again.

## Moving Flow Data

1. Settings → Storage → Storage engines, **Add connection** (or set `FLOWMON_CLICKHOUSE_*`) and **Test** it.
2. On the **Flow Store** row pick the connection and press **Move to ClickHouse**.

What happens, with Flowmon running and Flows arriving the whole time:

- New data is written to both engines. Reads still come from DuckDB.
- Each UTC day of every kind of Flow Data (raw Flows, Rollups, DNS Queries, Interface Counters, Device Health, SNMP hours, Top Remote IPs) is copied and its rows are counted on both engines. The card shows days copied and the time left. **Pause** stops copying; **Cancel move** abandons it and leaves everything on DuckDB.
- When every day matches, with writes held for an instant, reads switch to ClickHouse in one step. The footer says "Flow Store: moving to ClickHouse" until then.
- A restart in the middle is fine: the move picks up where it was. If ClickHouse is down the move waits and Flowmon keeps writing to DuckDB.

While it copies, Domain Rollups and Top Remote IPs are not built (the copy carries what was built), so the last hours of the Domains page lag until the switch; they catch up afterwards. While the move is paused, or waits because ClickHouse is down or a copy failed, they are built on DuckDB as usual and the days they changed are copied again. Retention keeps a raw day that Domain Rollups haven't counted yet until they have. Reprocessing is refused until the move is done, and a move won't start while a reprocess runs. Before it switches, the move compares every table and day on both engines by rows and by the sums of their numbers, and copies a day again when they differ. Only the days written to since that comparison are compared once more with writes held, for a minute at most. If a server is too slow for that, the writes go on, the move says that it waits, and it tries again until it fits. The current day is the one that takes longest late in the day (UTC) of a very busy store, so the check may only fit after midnight, when a new day begins. Until then the store stays on its old engine, with everything written to both.

A move takes as long as its data does: in a test with 30 days of 50,000 generated Flows a day (1.5 million Flows) it took 37 seconds to ClickHouse, with a restart in the middle.

## Moving back

Pick **DuckDB** on the same row and press **Move to DuckDB**. It works the same way and reuses whatever the old copy left in the DuckDB file: every day is copied over it. Moving back takes longer, since DuckDB takes rows slower than ClickHouse: in a test, a day of 1.2 million Flows (4 million rows with its Rollups and DNS Queries) took 31 seconds and a day of 3.6 million Flows 80 seconds, with Flows arriving meanwhile.

What arrives while a day is copied is kept for the new engine, in either direction: the first 300,000 Flows and other records in memory, the rest in a file in `/data` that needs about 110 bytes for each and is gone when the day is done. A store with 1,000 Flows a second needs up to about 200 MB for it. The file grows to 4 GB at most and always leaves 1 GB of the disk free; if that isn't enough, the move says that more was written than there is room to keep, and tries the day again. By the speeds measured above, that happens from roughly 4,000 Flows a second, sooner on a slower machine or a fuller disk. If the other engine takes Flows more slowly than they arrive, the move says so within a few minutes and tries the day again.

## What stays in /data after a move

- `flows.duckdb` keeps the settings, state, Exporters, Devices, Interfaces, Data Sources and the record of the move. It stays the Flow Store's file and its backup download still works.
- The old copy of Flow Data stays in that file until you press **Delete the old copy**. Nothing else deletes it. Delete it once you are happy. The space its tables took is reused by the state, but the file does not get smaller on its own; to shrink it, back up `/data`, stop Flowmon and export and re-import the database with DuckDB. Moving back to DuckDB while the old copy exists copies over it.
- `logs.duckdb` is the Log Store's, which moves on its own row.
- `secret.key` still seals the saved connection's password.

## Backups

Back up both places and restore them from the same time:

- `/data` as in [the deploy guide](deploy.md).
- ClickHouse with its own `BACKUP`:

```sql
BACKUP DATABASE flowmon TO Disk('backups', 'flowmon-2026-12-10.zip');
-- restore into an empty database:
RESTORE DATABASE flowmon FROM Disk('backups', 'flowmon-2026-12-10.zip');
```

The `backups` disk is a path you configure on the server (`storage_configuration`, plus `<backups><allowed_disk>`). The **Download a backup** button covers `flows.duckdb` only.

## Sizing

Raw Flows take space in proportion to Flows × days of raw retention. Rollups don't: they hold a row per key (Exporter, Local Host, Peer kind, ASN, country, protocol, service port) per minute or hour, so they grow with how many distinct keys are active in each bucket × buckets × retention, and a quiet network with a few hundred Flows a minute costs as much per Flow as a busy one costs little. Plan raw Flows by rate and Rollups by variety.

Measured on generated data, 30 days of 50,000 Flows a day (1.5 million Flows, 60 Local Hosts, 2,262 Remote IPs, 40 ASNs, 8 countries, 12 service ports, documentation addresses), after Domain Rollups and Top Remote IPs were built, in ClickHouse 25.8:

| | rows | size | per Flow |
|---|---|---|---|
| raw Flows | 1,510,170 | 70.6 MiB | 49 bytes |
| minute Rollups | 2,804,718 | 71.3 MiB | 50 bytes |
| hour Rollups | 1,150,373 | 20.8 MiB | 14 bytes |
| Domain Rollups (minute, hour) | 1,053,297 | 28.6 MiB | 20 bytes |
| Top Remote IPs (hour, day) | 540,625 | 11.6 MiB | 8 bytes |
| everything else | | 0.8 MiB | |
| **total** | | **203.8 MiB** | **141 bytes** |

The same data in DuckDB took 347 MiB.

Rules of thumb from this and from a 60 million Flow benchmark of one generated week (ADR 0010: 6.0 GiB, about 100 bytes per Flow in all, 2.9 GiB of it raw Flows):

- **Raw Flows:** 45 to 55 bytes per Flow, times the Flows of the retention. At 100 Flows a second, 7 days is about 60 million Flows and 3 GiB.
- **Rollups, all kinds:** between 1 and 2 Rollup rows per Flow in the generated data above (many keys per minute), at 25 to 50 bytes a row. That is a ceiling for a quiet network; a busy one with the same keys per minute costs a fraction per Flow. Hour Rollups and Top Remote IPs add a few percent of the minute Rollups' size per year of retention each.
- **Over the retention:** raw Flows are bounded by the raw retention (7 days by default), minute Rollups by 90 days, hour Rollups by 730 days. Expect the Rollups of a home network, whose key count per minute is small, in the low single GiB for the defaults, and measure your own after a week: Settings → Storage → Flow Store shows the size, and `FLOWMON_FLOW_STORE_MAX_GB` caps it. These are ranges, not a promise.

Give ClickHouse at least 4 GiB of memory for a home network and cap its queries.
