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

## Journal (Podman servers and systemd hosts)

A **Journal** Data Source receives a systemd journal from `systemd-journal-upload`, which ships with systemd. It takes the journal of a Podman server with its quadlets, containers and systemd units, with every field of every entry. The uploader remembers how far it got, and Flowmon drops lines it has stored already, so a restart of either side or an outage loses and doubles nothing.

### Add the Data Source

1. On **Sources → Logs**, choose **Add Journal** and name it after the server, for example "Podman server".
2. Flowmon shows the full address once, with the key as its last part: `https://flowmon.lan:443/journal/flm_...`. Copy it now; the key is sealed and can't be shown again. **Rotate key** makes a new one and the old one stops working at once.

`systemd-journal-upload` can't send a header, so the key can't be a Bearer token as it is for OTLP. It is in the address instead. Flowmon never writes the address to its own logs or answers, but a reverse proxy in front of it may log request paths. Keep the key out of the proxy's access log (or switch that log off for `/journal/`), and use HTTPS if the key crosses a network you don't trust. The uploader logs the address it sends to (for example "Upload to ... failed"), and a command line that carries it shows in the journal as `_CMDLINE`. Flowmon replaces anything shaped like a key (`flm_` and at least 20 more characters of letters, digits, `_` and `-`) with `flm_[redacted]` in every line it stores, from this and every other log Data Source. That covers the message, the names and values of fields, and values it stores as base64. It can't redact the journal on the sending host, so set the address in `journal-upload.conf` and never on a command line. A TLS client certificate would keep the key out of the URL, but Flowmon takes plain HTTP and leaves TLS to a proxy, so it can't check one.

### On the Podman server

1. Install the uploader. It is in the package `systemd-journal-remote` on Fedora, RHEL, Debian and Ubuntu.

   ```sh
   sudo dnf install systemd-journal-remote
   ```

2. Point it at Flowmon in `/etc/systemd/journal-upload.conf`. The uploader adds `/upload` itself.

   ```ini
   [Upload]
   URL=https://flowmon.lan:443/journal/<the key>
   ```

   For plain HTTP on Flowmon's own port, use `http://flowmon.lan:8080/journal/<the key>`.

   Two details of the uploader matter here. It adds `:19532` when the text after the scheme has no `:`, so `https://flowmon.lan/journal/<key>` becomes `.../<key>:19532/upload` and gets `401` for ever: always write the port, `:443` for HTTPS and `:80` for HTTP. And it appends `/upload` itself, so end the URL with the key and no slash (`.../<key>/` makes `//upload`, which a proxy or Flowmon answers with a redirect the uploader doesn't follow). Leave compression off; Flowmon answers `415` to a `Content-Encoding`.

3. Enable the service. It keeps its place in `/var/lib/systemd/journal-upload/state`.

   ```sh
   sudo systemctl enable --now systemd-journal-upload
   sudo systemctl status systemd-journal-upload
   ```

The row on **Sources** then shows "Last line received". If it stays at "Nothing yet", the status output says why: a `401` is a wrong key or a missing port, and a connection error is the address or a firewall.

4. Keep the uploader running through outages. It exits on any answer other than success and ignores `Retry-After`, and its unit's start limit leaves it failed after a few quick failures, for example while Flowmon is down for a minute. Add a drop-in with `sudo systemctl edit systemd-journal-upload`:

   ```ini
   [Unit]
   StartLimitIntervalSec=0

   [Service]
   RestartSec=10s
   ```

   This comes from reading the uploader's unit file and source, and was not tried on a real host. It loses nothing either way, because the uploader keeps its place and resends, but without the drop-in you may have to `systemctl restart` it after a long outage.

### Behind a reverse proxy

A first upload, or one after an outage, is one request with the whole backlog: tens of megabytes, sent as a chunked stream. A proxy that limits or buffers request bodies breaks it.

- nginx: for the location of `/journal/`, set `client_max_body_size 0;` (the default is 1 MB and answers `413`), `proxy_request_buffering off;` and `proxy_http_version 1.1;`, and `access_log off;` so the key stays out of its log.
- Caddy's `reverse_proxy` streams request bodies and sets no limit by default, so it needs nothing for this. Leave `request_body max_size` unset for `/journal/`, and take `/journal/` out of the access `log`.
- Traefik has no request body limit unless the `buffering` middleware is used, in which case set `maxRequestBodyBytes` high or leave it off for this router.

### Containers and quadlets

Podman logs containers to the journal by default on systemd distributions (`podman info --format '{{.Host.LogDriver}}'` says `journald`). A quadlet is a systemd unit, so its container logs under that unit. Each line arrives with:

- the **host** (`_HOSTNAME`), the **unit** (`web.service`) and the **container** (`CONTAINER_NAME`),
- the **app** (`SYSLOG_IDENTIFIER`, which is `conmon` unless the container has a `--log-opt tag=`),
- the severity (`PRIORITY`),
- other fields under their journal names, such as `CONTAINER_ID`, `IMAGE_NAME` and `_PID`.

### Rootless containers

Rootless containers and quadlets in `~/.config/containers/systemd/` log to the user's own journal (`user-<uid>.journal`), not the system journal. Make sure the uploader sends it:

- Keep the journal on disk: `/var/log/journal` exists, or `Storage=persistent` is set in `/etc/systemd/journald.conf`.
- Check that your user's lines are in the journal at all with `sudo journalctl _UID=1000 --lines 5`. `systemd-journal-upload` reads the system and user journals together unless it is started with `--system` or `--user`. Its service user is in the group `systemd-journal`, which journald lets read user journals.
- If the lines of a rootless container never arrive in Flowmon although `journalctl` shows them, check `systemctl status systemd-journal-upload` for a permission error on `user-<uid>.journal`.

This part was not tried on a live rootless host: Flowmon's tests send synthetic journal files made with `systemd-journal-remote`.

A rootless quadlet's lines carry both `_SYSTEMD_USER_UNIT` (`web.service`) and `_SYSTEMD_UNIT` (`user@1000.service`). Flowmon shows the user unit as the unit and keeps the other as a field.

systemd's own lines about a unit ("Main process exited", "Failed with result") are written by the service manager, so their `_SYSTEMD_UNIT` is `init.scope` or `user@1000.service`. Flowmon takes the unit from the field that names the unit they are about: `USER_UNIT`, then `UNIT`, then `COREDUMP_USER_UNIT`, then `COREDUMP_UNIT`, then `_SYSTEMD_USER_UNIT`, then `_SYSTEMD_UNIT`. A crash-looping quadlet's restarts then carry its own unit.

### Docker hosts

Docker can log to the journal too, with the `journald` log driver. Set it for one container with `docker run --log-driver=journald ...`, or for all in `/etc/docker/daemon.json`:

```json
{ "log-driver": "journald" }
```

Restart Docker. New containers then log with `CONTAINER_NAME` and `CONTAINER_ID`, and the same uploader sends them. `docker logs` keeps working.

### What Flowmon does with an entry

- `_HOSTNAME` is the host, `SYSLOG_IDENTIFIER` the app, `CONTAINER_NAME` the container, `MESSAGE` the message and `_SOURCE_REALTIME_TIMESTAMP` the time (when the sender wrote the line), or `__REALTIME_TIMESTAMP` (when journald got it) if there is none. A repeated `MESSAGE` is joined by newlines; a repeated `_HOSTNAME` shows its first value as the host, and all of them in the field. `PRIORITY` is the severity: it is already the syslog scale.
- Every other field is kept under its journal name. Journal internals that say nothing to a reader (`_BOOT_ID`, `_MACHINE_ID`, the monotonic timestamp, `_CAP_EFFECTIVE`, `_SELINUX_CONTEXT`, `_SYSTEMD_INVOCATION_ID`) are left out. `__CURSOR` is kept.
- Binary fields are safe. A value that holds a newline is kept as it is. A value that isn't text is stored as `base64:` and the bytes in base64. A message that isn't text is shown with replacement characters, and its exact bytes stay in the field `MESSAGE`.
- A value over 1 MiB, an entry over 4 MiB, or more than 1024 fields in an entry are cut, and the field `flowmon_cut` names what was cut (up to 64 names, then "and N more"). An entry of more than ten times 1024 fields is not a journal entry and is answered `400`. Flowmon never refuses an entry for its size, because the uploader would then send it again for ever.
- As for OTLP, a line older than the log retention or a day ahead is filed at the time Flowmon received it, with the sender's time in `sender_time`.

### No lost lines, no doubled lines

- The uploader keeps its place until Flowmon answers `202`. It resends the batch if it got no answer, so Flowmon has to drop what it has already stored.
- Flowmon does that with `__CURSOR`: for each journal it remembers the furthest sequence number and the latest time it stored, and drops an entry at or before both. Those come from the lines in the Log Store, which keep their cursor, so after a Flowmon restart they are rebuilt from the newest 5,000 lines of the source and of each of its hosts, for up to 10,000 hosts, busiest first (a host has a journal of its own, so a quiet one isn't forgotten while another sends a lot). No extra state is kept, and it holds one small entry per journal, however many lines there are. A server restored from a backup repeats sequence numbers but not times, so its lines are not dropped.
- A journal that went back (a snapshot was reverted, a VM restored) is recognised from its entries: one with the furthest stored sequence number and another hash (the `x=` part of the cursor), or with a lower sequence number and a time later than any stored, starts that journal's state again from it, so the new lines are kept. Only the furthest entry's hash is kept, so a journal that goes back to before the furthest stored sequence number and writes entries with times at or before the latest stored one can't be told from a resend, and those lines are dropped.
- When the Log Store's write queue is full, Flowmon waits up to five seconds for room, which slows the upload down, and then answers `503` with `Retry-After`. The uploader keeps its place and, with the drop-in above, sends the batch again later.
- While Flowmon is stopped, the uploader gets connection errors, keeps its place, and sends everything when Flowmon is back.
- A request can legitimately be a whole backlog, because the uploader sends all it hasn't sent in one request, and after a failure it starts again with entries Flowmon already has. Flowmon reads it as it streams in and queues it a thousand lines at a time (or 8 MiB). Each read that brings bytes gives the request 30 more seconds, as long as it arrives at 64 KiB/s (about half a megabit) or faster, so a slow link still gets a resend across but a trickle is cut off. A request that brings more than 1 GiB of new entries is answered `413` after the first 1 GiB is stored, and the next attempt carries on.
- Entries without a `__CURSOR` can't be deduplicated, are always stored, and don't count towards that limit.
- Known limit: an entry counts as stored once the write queue has it. If the Log Store then fails to write it, the line is lost although the uploader was told `202`; Flowmon logs that error.

### Check it works

```sh
curl -i -X POST https://flowmon.lan/journal/<the key>/upload \
  -H "Content-Type: application/vnd.fdo.journal" --data-binary $'MESSAGE=hello\n\n'
```

`202` means the key and address are right. `401` is a wrong key. The line shows under **Sources** as "Last line received" and in the log search.
