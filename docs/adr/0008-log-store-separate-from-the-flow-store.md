# The Log Store is separate from the Flow Store, behind an engine interface with no SQL

Status: accepted (2026-12-08). Part of epic #212; ticket #214.

Flowmon collects logs from servers and apps (journal, OTLP, later syslog) and from itself. They take far more space than Flows, they arrive in bursts, and a log line can hold secrets and personal data.

## Decision

- **The Log Store is its own store**, in its own DuckDB file, `/data/logs.duckdb`, not in the Flow Store (ADR 0001). DuckDB allows one writer per file, so a burst of logs can never hold up flow ingest, and logs get their own retention, disk budget and backups. The footer lists it next to the Flow Store, with each store's engine, which `/api/status` reports.
- **The engine interface has no SQL.** `logstore.Engine` is a set of named operations that take and return Flowmon's own types: `Append`, `Search`, `Tail`, `Session`, `Count`, `Days`, `CountDay`, `ExportDay`, `ImportDay`, `DropDay`, `Disk`. Cursors are opaque strings only the engine that made them reads. Each engine is its own package and writes its own SQL. There is still no general query layer (ADR 0001).
- **Time is partitioned by day.** A Log Line is filed under the UTC day of the time the sender gave it. `Days`, `CountDay`, `ExportDay`, `ImportDay` and `DropDay` are part of the interface. Retention and the disk budget use only `Days`, `DropDay` and `Disk` (in `logstore.Keeper`), so they work the same for every engine, and moving a store between engines (#225) uses only the day operations. `ImportDay` replaces a day all at once or not at all, so an interrupted copy is repeated safely.
- **One test suite per interface.** `logstoretest.Run` checks every operation against a plain Go model of the answer: filters, ordering, paging, following the log, spans, counts, the day operations and the failure cases. An engine is done when it passes. A mutation such as `Search` ignoring severity makes it fail.
- **Writes go through one bounded queue** (`logstore.Queue`), drained by a single writer in batches. `Append` never waits: on a full queue it returns a `*FullError` (`errors.Is(err, ErrFull)`) with a retry time at once, and counts the refused lines per Data Source. Receivers turn that into 503 with `Retry-After` (OTLP, journal) or stop reading (TCP syslog). The queue accepts a batch whole or not at all, and sets the time received itself. While the engine fails, whatever the reason, the writer keeps its lines and tries again, so the queue fills and the same back-pressure reaches the senders. Dropping what the server refuses would lose every line behind a `200` for as long as a right or a table is missing. Final are only a line the engine finds invalid and a single line the server keeps refusing while others go in; without the second, one bad line would hold up every later one. To find such a line, and to get a batch into a server it is too big for, the writer halves a batch after three failed tries ([ADR 0010](0010-storage-engines.md) says why that stores nothing twice). A sender that waits for room and tries again itself (`Offer`) is counted as refused only when it gives up.
- **Senders are Data Sources** (ADR 0005 planned log shipping as one). A Data Source's ID is the `Source` of its Log Lines. Sending authenticates with the Data Source's own key, not a user's token.
- **Severity is one scale**, the syslog levels 0 to 7, mapped from OpenTelemetry severity numbers and journal `PRIORITY`.
- **Only Admins and Operators read logs**: the permission `logs:read`. Viewers don't have it, and a token carries it only if its owner's role does.
- **Retention** is a number of days (default 30, `FLOWMON_RETENTION_LOGS`) on Settings, Storage, Retention. The **disk budget** is `FLOWMON_LOG_STORE_MAX_GB` (none by default). Both drop whole days, oldest first. The budget never drops the current UTC day, so a budget below one day of logs is reported as over rather than met.

The same pattern, an interface of named operations, day operations and a shared test suite per engine, applies to the Flow Store's bulk data in #213, which builds on this ADR.

## Consequences

- A second engine (ClickHouse, #224) is a new package plus passing `logstoretest.Run`. Nothing that calls the Log Store changes.
- Lines are filed by the sender's clock. A sender with a wrong clock files lines under the wrong day, and a replayed old line lands in an old day, which retention then drops. A `Time` more than a day ahead of Flowmon's is replaced by the time received.
- `Session` and `Count` scan day tables without an index. Search on text is a substring scan. That is fast enough for the volume of a home network and a few servers, and an engine built for it (ClickHouse) can do better behind the same interface.
- The Log Store's file is backed up with the data volume, not with the Flow Store's download. A download for it is not part of #214.
