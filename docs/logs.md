# Logs

Flowmon keeps the logs of your servers and apps in its Log Store, apart from Flows (ADR 0008). Each sender is a Data Source on the Sources page, under **Logs**. Sending uses the Data Source's own key, not a user's API token, so disabling a user never stops log shipping. Only Admins and Operators can read logs, because logs often hold secrets and personal data.

Log lines are kept for the log retention (30 days unless changed under **Settings → Retention**, or `FLOWMON_RETENTION_LOGS`).

## The Logs page

**Logs** in the sidebar (Admins and Operators) lists Log Lines newest first. Click a line for its whole message and every field, each with a filter button. The view is in the URL, so you can share it: the time range, minimum severity, Data Source, host, app, unit and container, text or regex search, and extra field filters.

- **Show session** on a line with a span ID lists every line of that span, in order.
- **Group by** unit, container or app shows each group with its count; open one to read its lines.
- **Live tail** follows new lines that match the filters, ignoring the time range. Scrolling down pauses it, and the "N new lines" pill resumes it.
- A regex searches at most the newest 24 hours of the range, and the page says so when it cuts the range.

## System logs

**System logs** in the sidebar (Admins only, under Manage) shows what Flowmon itself logs, so you can troubleshoot without `docker logs` or a restart. It has the Logs page's table, filters, Live tail and Download, with a **Component** filter (`collector`, `ingest`, `rollup`, `retention`, `datasource.adguard`, `datasource.snmp`, `notify`, `auth`, `http`, `logs` and others). **Download** saves the lines shown as JSON Lines, to attach to a bug report. "System logs around this time" on an Event in Notifications → Activity opens the page at the minutes around it.

- **Log level.** Starts at `FLOWMON_LOG_LEVEL`. Switch it to Debug, Info, Warn or Error for 15 minutes, 1 hour or until restart. It goes back to the starting level by itself, so debug logging isn't left on by mistake. The page shows the level and when it goes back. The change applies to the container's own log too. The change goes in the audit log with its real end time, and so does the return: by itself after the time set, or at the next start when a restart ended it.
- **Debug records** say what the collector received (one summary a minute, not one record per datagram), each Data Source poll, each Rule evaluation and delivery attempt, OIDC sign-in steps, migrations, and Rollup and retention runs.
- **Memory first.** Flowmon keeps its last 20,000 records in memory (and at most about 16 MiB) and writes every record to the Log Store too. The page reads memory first and continues from the Log Store for older records, so it still works when the Log Store can't be read; it then says so. If the Log Store file can't be opened at start, such as when it isn't writable, Flowmon still starts: it logs why, answers 503 with `Retry-After` to log senders (OTLP, journal) so they keep their lines and retry, counts those lines as refused, and System logs shows the memory buffer. The Log Store card says why it can't be read. A restart empties memory, and the Log Store keeps the history.
- **Retention.** The Log Store keeps Flowmon's logs for 7 days unless you change it on this page, up to the Logs retention. The Logs retention (Settings → Retention) and the disk budget (`FLOWMON_LOG_STORE_MAX_GB`) also cap it, and the budget can drop days sooner; the page shows the value in effect.
- **No secrets.** An attribute, or a group, named like `password`, `secret`, `token`, `key`, `authorization`, `credential`, `cookie`, `pass`, `pwd`, `dsn` or `community` is replaced with `[redacted]` before any output sees it, on stdout too; so are secret-named keys of a map value. A secret inside a string (a URL with a password) is not found. Values over 2 KiB are shortened in System logs, not on stdout.
- Only Admins can read these logs (`system:logs`). The Logs page, its filters, Live tail and Sessions, and the Log Store card leave Flowmon's own lines out for everyone else.

![System logs, wide](images/system-logs-wide-light.png)

## OTLP logs (Stalwart and other OpenTelemetry apps)

An **OTLP logs** Data Source receives OTLP over HTTP at `POST /otlp/v1/logs` on Flowmon's web port. It takes protobuf and JSON bodies, with or without gzip. Anything that has an OpenTelemetry log exporter can send to it.

### Add the Data Source

1. On **Sources → Logs**, choose **Add OTLP logs** and name it, for example "Stalwart".
2. Flowmon shows the key once. Copy it now; it is sealed and can't be shown again. If you lose it, **Rotate key** makes a new one and the old one stops working at once.
3. The row shows the address to send to, `<Public URL>/otlp`. Without a Public URL it shows the address you opened Flowmon at. Set the Public URL under Settings if senders reach Flowmon another way.

The row's health is **Last line received** and how many lines arrived in the last minute at that time. A key only works while its Data Source is on.

### What Flowmon does with a record

- `service.name` becomes the app and `host.name` the host. Resource, scope and record attributes become fields, a record's own winning over its scope's and resource's.
- OpenTelemetry severity maps onto the syslog scale (ERROR is error, WARN is warning, INFO is info, DEBUG and TRACE are debug).
- Trace and span IDs are kept, so the lines of one Stalwart session can be found by span.
- A line whose time is older than the log retention, or more than a day ahead, is filed at the time Flowmon received it, and the sender's time is kept in the field `sender_time`. A sender with a wrong clock therefore can't create a day of logs for each date it claims.
- A record with neither a body nor an attribute is refused and counted in the response's `partial_success`.
- Flowmon answers 401 for a missing or wrong key, 413 for a request over 4 MiB (16 MiB once decompressed), and 503 with `Retry-After` when its write queue is full. OTLP senders retry on 503.
- `/otlp/v1/traces` and `/otlp/v1/metrics` answer 404: Flowmon takes logs only.

### Stalwart

These steps were checked against Stalwart 1.2 and its [Tracer reference](https://stalw.art/docs/ref/object/tracer).

Add a tracer of type `OtelHttp` under **Settings → Telemetry → Tracers** in Stalwart's web interface:

```json
{
  "@type": "OtelHttp",
  "url": "https://flowmon.lan/otlp",
  "httpAuth": {
    "@type": "Bearer",
    "bearerToken": { "@type": "Value", "secret": "<the key Flowmon showed>" }
  },
  "enableSpanExporter": false,
  "level": "info"
}
```

- `url` is the address Flowmon's row shows. Stalwart adds `/v1/logs` itself.
- `enableSpanExporter` must be `false`. Spans go to `/v1/traces`, which Flowmon refuses.
- To keep the key out of the configuration, use `{"@type": "EnvironmentVariable", "variableName": "FLOWMON_OTLP_KEY"}` or `{"@type": "File", "filePath": "..."}` instead of `Value`.

Stalwart sends only the events at or above `level`, and some security events sit below `info` by default. In particular `auth.failed` is not sent at `info`. Raise just that event, rather than turning on `debug` for everything, with an `EventTracingLevel` (under **Settings → Telemetry**):

```json
{ "event": "auth.failed", "level": "info" }
```

Add the same for any other event you want, such as `delivery.delivered`. Restart Stalwart after changing tracers.

Each event arrives as one log line. Its message is the event's description ("Authentication failed"), its fields are the event's attributes (`remoteIp`, `remotePort`, `accountName`, `listenerId`, `reason` and so on), and the span and trace IDs are kept. Stalwart's times have a resolution of one second.

### Reaching Flowmon from a Docker container

`localhost` inside the Stalwart container is the container, not Flowmon. Pick one:

- **A shared network.** Put both containers on one Docker network and use Flowmon's container name: `url` is `http://flowmon:8080/otlp`. Nothing is published to the host.
- **A published port.** Flowmon listens on the host's port 8080. From the container, use the host's LAN address, for example `http://192.168.88.2:8080/otlp`, or add `--add-host host.docker.internal:host-gateway` and use `http://host.docker.internal:8080/otlp`. A host firewall often blocks traffic from the Docker bridge to the host; if the tracer never connects, test with `curl` from inside the Stalwart container.

Flowmon takes plain HTTP on its port. Put it behind a TLS reverse proxy if the key crosses a network you don't trust.

### Check it works

Make a wrong login on Stalwart, and open **Sources**: the row shows "Last line received" with a time a few seconds ago. If it says "Nothing yet", test the address from the Stalwart host:

```sh
curl -i -X POST https://flowmon.lan/otlp/v1/logs \
  -H "Authorization: Bearer <key>" -H "Content-Type: application/json" -d '{}'
```

`200` means the key and address are right. `401` is a wrong key.
