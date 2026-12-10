# Running Flowmon with ClickHouse

Flowmon keeps raw Flows, Rollups and logs in the built-in DuckDB unless you connect ClickHouse and move a store to it. This guide says when that is worth doing, how to run both side by side, and how to move Flow Data (the Flow Store's bulk data) there and back without a gap. Settings and state (Exporters, Devices, Data Sources, Host Labels, notification rules) always stay in `/data`.

## When ClickHouse is worth it

Stay on DuckDB unless one of these is true:

- Flows arrive faster than about 1,000 a second for long stretches, or you keep weeks of raw Flows at that rate. A 100 Flows a second network is 8.6 million Flows a day and DuckDB copes.
- Reprocessing an Exporter's days takes too long. Measured on one generated day of 8.6 million Flows, reprocessing took about 40 minutes on DuckDB and 3 minutes on ClickHouse.
- You want the data on a separate machine or disk from Flowmon, or already run ClickHouse.

ClickHouse adds a server to run, upgrade and back up. Flowmon needs ClickHouse 24.8 or newer.

## A compose.yaml with ClickHouse

```yaml
services:
  clickhouse:
    image: clickhouse/clickhouse-server:25.8
    restart: unless-stopped
    ports:
      - "127.0.0.1:9000:9000"   # the native port; keep it off the network
    volumes:
      - clickhouse-data:/var/lib/clickhouse
      - ./clickhouse-users.xml:/etc/clickhouse-server/users.d/flowmon.xml:ro
    ulimits:
      nofile: { soft: 262144, hard: 262144 }
  flowmon:
    image: ghcr.io/jkop-xyz/flowmon:latest
    network_mode: host
    restart: unless-stopped
    depends_on: [clickhouse]
    volumes:
      - flowmon-data:/data
    environment:
      FLOWMON_CLICKHOUSE_HOST: 127.0.0.1
      FLOWMON_CLICKHOUSE_DATABASE: flowmon
      FLOWMON_CLICKHOUSE_USER: flowmon
      FLOWMON_CLICKHOUSE_PASSWORD_FILE: /run/secrets/clickhouse_password
volumes:
  clickhouse-data:
  flowmon-data:
```

Flowmon uses host networking (see [the deploy guide](deploy.md)), so it reaches ClickHouse on the host's `127.0.0.1`. Setting `FLOWMON_CLICKHOUSE_*` only makes the connection; nothing moves until you press **Move** (below). You can add the connection in Settings → Storage → Stores instead.

## Users and rights

Give Flowmon its own database and user. The user needs `CREATE TABLE`, `INSERT`, `SELECT`, `ALTER` (partition swaps, deletes and mutations), `OPTIMIZE`, `TRUNCATE` and `DROP` on that database, and `CREATE DATABASE` if the database doesn't exist yet. `clickhouse-users.xml`:

```xml
<clickhouse><users><flowmon>
  <password_sha256_hex>REPLACE_WITH_SHA256_OF_THE_PASSWORD</password_sha256_hex>
  <networks><ip>127.0.0.1</ip></networks>
  <profile>default</profile><quota>default</quota>
  <access_management>0</access_management>
  <grants><query>GRANT CREATE DATABASE, CREATE TABLE, INSERT, SELECT, ALTER, OPTIMIZE, TRUNCATE, DROP ON flowmon.* TO flowmon</query></grants>
</flowmon></users></clickhouse>
```

**Test** on the Stores card names the first missing right. Only one Flowmon may use a database: a second one is refused. The Log Store can share the database.

## TLS

Turn on `FLOWMON_CLICKHOUSE_TLS=true` (Settings has the same switch) and use the server's secure native port, `9440` by default. Flowmon checks the server's certificate against the system roots; for a private CA, add it to the image's trust store. `FLOWMON_CLICKHOUSE_TLS_SKIP_VERIFY=true` skips the check and should only be a stop-gap. Don't expose port 9000 beyond the host without TLS.

## Moving Flow Data

1. Settings → Storage → Stores, **Add connection** (or set `FLOWMON_CLICKHOUSE_*`) and **Test** it.
2. On the **Flow Store** row pick the connection and press **Move to ClickHouse**.

What happens, with Flowmon running and Flows arriving the whole time:

- New data is written to both engines. Reads still come from DuckDB.
- Each UTC day of every kind of Flow Data (raw Flows, Rollups, DNS Queries, Interface Counters, Device Health, SNMP hours, Top Remote IPs) is copied and its rows are counted on both engines. The card shows days copied and the time left. **Pause** stops copying; **Cancel move** abandons it and leaves everything on DuckDB.
- When every day matches, with writes held for an instant, reads switch to ClickHouse in one step. The footer says "Flow Store: moving to ClickHouse" until then.
- A restart in the middle is fine: the move picks up where it was. If ClickHouse is down the move waits and Flowmon keeps writing to DuckDB.

While it moves, Domain Rollups and Top Remote IPs are not built (the copy carries what was built), so the last hours of the Domains page lag until the switch; they catch up afterwards. Reprocessing is refused until the move is done. If you move Flow Data *into* DuckDB, the DuckDB file is locked for each table-day while it is copied, so Devices' address history pauses for that long.

The size of a move is its data: the 1.5 million Flow acceptance run below copied 30 days in 37 seconds to ClickHouse, with a restart in the middle.

## Moving back

Pick **DuckDB** on the same row and press **Move to DuckDB**. It works the same way and reuses whatever the old copy left in the DuckDB file: every day is copied over it. Moving back takes longer, since DuckDB takes rows slower than ClickHouse (about 10 minutes in the same run).

## What stays in /data after a move

- `flows.duckdb` keeps the settings, state, Exporters, Devices, Interfaces, Data Sources and the record of the move. It stays the Flow Store's file and its backup download still works.
- The old copy of Flow Data stays in that file until you press **Delete the old copy**. Nothing else deletes it. Delete it once you are happy, and the file shrinks to its state-only size. Moving back to DuckDB while the old copy exists copies over it.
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

Measured on generated data: 30 days at 50,000 Flows a day (1.5 million Flows, 60 Local Hosts, 2,262 Remote IPs, documentation addresses), after Domain Rollups and Top Remote IPs were built. The generator is not part of Flowmon.

| | rows | ClickHouse | per Flow |
|---|---|---|---|
| raw Flows | 1,510,170 | 70.6 MiB | 49 bytes |
| minute Rollups | 2,804,718 | 71.3 MiB | 50 bytes |
| hour Rollups | 1,150,373 | 20.8 MiB | 14 bytes |
| Domain Rollups (minute, hour) | 1,053,297 | 28.6 MiB | 20 bytes |
| Top Remote IPs (hour, day) | 540,625 | 11.6 MiB | 8 bytes |
| everything else | | 0.8 MiB | |
| **total** | | **203.8 MiB** | **141 bytes** |

The same data in DuckDB took 347 MiB, 241 bytes a Flow.

To size your own network, multiply Flows a day by 49 bytes for each day of raw retention, and add the Rollups: about 140 bytes per Flow for each day you keep them, at most (this data spreads each minute's Flows over many keys, so it is the pessimistic case; a home network has fewer). I extrapolated linearly from this run and checked it against an earlier 60 million Flow benchmark (ADR 0010: 6.0 GiB for 7 days of 8.6 million Flows a day, 100 bytes a Flow). For 100 Flows a second with the default retention (7 days raw, 90 days of minute Rollups, 730 of hour): about 3 GiB of raw Flows and a few GiB of Rollups. The disk cap (`FLOWMON_FLOW_STORE_MAX_GB`) works on ClickHouse too and counts only Flow Data's tables.

Give ClickHouse at least 4 GiB of memory for a home network and cap its queries; the shared test server in this work ran out at 5.4 GiB with several heavy queries at once.
