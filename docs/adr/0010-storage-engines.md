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
