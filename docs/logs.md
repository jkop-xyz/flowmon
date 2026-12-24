# Logs

Flowmon keeps the logs of your servers and apps in its Log Store, apart from Flows (ADR 0008). Each sender is a Data Source on the Sources page, under **Logs**. Sending uses the Data Source's own key, not a user's API token, so disabling a user never stops log shipping. Syslog has no key to send, so a Syslog Data Source takes an allowlist of sender addresses instead (see below). Only Admins and Operators can read logs, because logs often hold secrets and personal data.

Log lines are kept for the log retention: 30 days unless changed under **Settings → Storage → Retention**, on the **Log Store** row there, or with `FLOWMON_RETENTION_LOGS`. A Data Source can have a [retention of its own](#how-long-each-data-source-is-kept).

## The Logs page

**Logs** in the sidebar (Admins and Operators) lists Log Lines newest first. Click a line for its whole message and every field, each with a filter button. The view is in the URL, so you can share it: the time range, minimum severity, Data Source, host, app, unit and container, the search, and extra field filters.

- **The search** looks in the message, the host, app, unit, container and sender, and the value of every field. When the text isn't in what a row shows, the row says where it is, such as `accountName: alice`. To search only messages, pick **Message** in front of the search box, or **Regex** for a regular expression. Trace and span IDs are found only as a whole. Ctrl K offers the same search.
- **The chart** above the list counts the lines that match per step, stacked by severity, over the time range: a step of a minute for an hour, 15 minutes for a day, a day for 90 days. Drag across it, click it, or use the arrow keys to pick a window, then zoom Logs to it or open the Flows of that window. Click a severity in its legend to show that severity and the more severe ones (the minimum severity filter); click it again to show all.
- **Context** on an expanded line: **± 2 min from this host** shows every line of the line's host in the four minutes around it, with the other filters cleared. For each address the line names, **Flows of this address around this time** opens the Flow Explorer, and its Remote IP or Local Host page is a link too, as is the line's Device.
- **Show session** on a line with a span ID lists every line of that span, in order.
- **App or unit** is one menu, like the column: apps, such as a program or a MikroTik topic, and below them the systemd units of senders that name them. Picking one lets go of the other. To filter on both, use the filter buttons of an expanded line. A menu with nothing to pick isn't shown.
- **Group by** unit, container or app shows each group with its count; open one to read its lines.
- **Refreshing.** While the top of the list is in view, new lines show up every 30 seconds. **Search** gets them at once.
- **Live tail** follows new lines that match the filters, ignoring the time range. Scrolling down pauses it, and the "N new lines" pill resumes it.
- A regex searches at most the newest 24 hours of the range, and the page says so when it cuts the range.

### How long each Data Source is kept

The table under Settings → Storage → Log Store has a row for each Data Source that sent lines since Flowmon started or has lines stored.

- **Stored** is about how much of the Log Store its lines take. No engine keeps count of that, so Flowmon divides the store's size by the length of the lines' text.
- **Kept for** is how long its lines stay. Press it to give one Data Source a time of its own, shorter or longer than the log retention: a noisy router 7 days, say, and your servers 90. The other Data Sources keep the log retention.

Lines go a whole day (UTC) at a time, within ten minutes of being too old. The disk budget (`FLOWMON_LOG_STORE_MAX_GB`) still drops the oldest day of every Data Source when it is full.

The built-in store compresses the lines by itself. ClickHouse does too.

### Deleting lines

Retention deletes old lines by itself. To delete some now, press **Delete lines** on the Logs page. This needs the right to change Data Sources. Pick the Data Source, or every one, then choose between all lines, those older than a number of days, and those that the page's filters match. You can narrow it to the less severe ones, such as only `debug`. The dialog says how many lines that is before anything is deleted. A source that goes on collecting keeps every line that arrives afterwards.

- **With the Data Source.** When you delete a Data Source that collects logs, **Also delete its log lines** takes the lines with it. Without it they stay until their retention ends, under "deleted source". Pick that name in the filter to delete them later.
- **In Settings.** The table under Settings → Storage → Log Store has a bin on each Data Source's row that opens the same dialog, and **Delete old lines** for all of them at once. A deleted source's row goes with its lines.
- **In the background.** A large delete goes on after the dialog has closed, also over a restart, and is tried again while the Log Store can't be reached.
- **Not undoable.** Only a backup has the lines afterwards. Flowmon's own lines can't be deleted here; [their retention](#diagnostics-system-logs) decides how long they stay.

The built-in store frees the space at once. On ClickHouse it is free once the server has merged the day's parts.

## Diagnostics (System logs)

**Diagnostics** (Settings → Diagnostics, Admins only) shows what Flowmon itself logs, so you can troubleshoot without `docker logs` or a restart. It has the Logs page's table, filters, Live tail and Download, with a **Component** filter (`collector`, `ingest`, `rollup`, `retention`, `datasource.adguard`, `datasource.snmp`, `datasource.syslog`, `notify`, `auth`, `http`, `logs` and others). **Download** saves the lines shown as JSON Lines, to attach to a bug report. "System logs around this time" on a Data Source health or Flow collection Event in Activity opens the page at the minutes around it. An Event about a Device, a Local Host or an Exporter links instead to its own lines on the Logs page around that time ("Log lines from this Device around this time"), for those who may read Logs. The Logs page shows Flowmon's own lines among the others. Turn off **Flowmon's own lines** to hide them; the browser remembers it. The lines and the switch are for Admins only.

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

- `service.name` becomes the app and `host.name` the host. A line without `host.name` gets the **Host** set on the Data Source, if any. Flowmon doesn't take the sender's address for it, as that can be a proxy's or a VPN gateway's. Resource, scope and record attributes become fields, a record's own winning over its scope's and resource's.
- OpenTelemetry severity maps onto the syslog scale (ERROR is error, WARN is warning, INFO is info, DEBUG and TRACE are debug).
- Trace and span IDs are kept, so the lines of one Stalwart session can be found by span.
- A line whose time is older than the log retention, or more than a day ahead, is filed at the time Flowmon received it, and the sender's time is kept in the field `sender_time`. A sender with a wrong clock therefore can't create a day of logs for each date it claims.
- A record with neither a body nor an attribute is refused and counted in the response's `partial_success`.
- Flowmon answers 401 for a missing or wrong key, 413 for a request over 4 MiB (16 MiB once decompressed), and 503 with `Retry-After` when its write queue is full. OTLP senders retry on 503. [When the Log Store is down](#when-the-log-store-is-down) says when that happens.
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

Each event arrives as one log line. Its message is the event's description ("Authentication failed"), its fields are the event's attributes (`remoteIp`, `remotePort`, `accountName`, `listenerId`, `reason` and so on), and the span and trace IDs are kept. Stalwart's times have a resolution of one second. It sends no `host.name`: set **Host** on the Data Source to the mail server's name to have one on each line.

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

## When a sender goes quiet

Every log Data Source has a **Quiet after** setting, 30 minutes unless changed: after that long without a line, the row turns **Failing** with "No lines for 42 minutes", and the built-in "Data Source failing" Rule reports it once it has lasted its usual 2 minutes. The next line makes the row healthy again and the Rule sends "recovered". Set it to a time such as `2h` or `1d` (at least `1m`), or to `never` for a sender that is quiet by nature, such as a server that logs once a day. "Lines in the last minute" falls back to 0 on its own while the sender is silent. A failure of another cause, such as a Syslog port that can't be bound, shows instead of the quiet message until it is over.

## When the Log Store is down

This matters most when the Log Store is on [ClickHouse](clickhouse.md), whose server can restart, be unreachable or refuse lines while Flowmon runs.

- Flowmon keeps the lines it has accepted in its write queue, in memory, and tries again until the Log Store takes them: after a quarter of a second at first, then up to every five seconds. The reason makes no difference: a server that is down or overloaded, a full disk, a missing right, a changed password and a missing table are all waited for. Each line is then stored once, also when the connection broke after ClickHouse had stored it.
- The queue holds 100,000 lines or about 128 MiB of them, whichever comes first. When it is full, nothing more is accepted, and what happens to new lines depends on the sender (below).
- A banner says that the Log Store isn't taking lines. The **Log Store** row under Settings → Storage has the reason and how many lines wait, and `/metrics` has `flowmon_logstore_queue_length`. A server that hangs is reported after about five seconds.
- Lines go to the Log Store at most 5,000 or about 8 MiB at a time. If the server keeps refusing a batch, for example because its memory limit is too low, Flowmon sends smaller ones.
- A line is dropped only if it can't be stored: its time is outside the years 1900 to 2299, or the server keeps refusing it alone while other lines go in. It is counted as **Failed** in that row and logged. While the server refuses every line, all of them wait.
- If another Flowmon takes over the ClickHouse database, this one accepts no more log lines and keeps the ones that wait. Restart it once the other one is stopped.
- Lines in the queue are lost when Flowmon stops. If the Log Store is down at that moment, Flowmon tries for three more seconds (up to ten if the server hangs), then logs how many lines it lost, while it goes on writing the last Flows. Its own records from then on go to its standard output only. If Flowmon is killed or crashes, it can't log that. So start ClickHouse again before you restart Flowmon.

With the built-in DuckDB there is no server to lose. If a write to its file fails, for example because the disk is full, the lines wait in the same way.

### What senders see

A mistake such as a revoked right can stop the Log Store for days. Flowmon's memory stays bounded, so once the queue is full the lines are up to the senders:

| Sender | While the queue is full |
|---|---|
| OTLP | Gets `503` with `Retry-After` and keeps its lines as far as its own buffer and retry limit allow. After that it drops them, on its side. |
| Journal | Gets `503`. The lines stay in the journal, and the uploader sends them later, unless journald has deleted them by then to stay within its size limit. |
| Syslog over TCP or TLS | Flowmon stops reading, so the sender stalls. One with a queue of its own, such as rsyslog with a disk queue, loses nothing until that is full. **One without a queue can block the program that writes the log**, until the Log Store works again or the Data Source is disabled. |
| Syslog over UDP | The lines are lost and counted on the Data Source's row. UDP can't be told to wait. |
| Flowmon itself | Its own records are kept in memory only. |

So give a TCP syslog sender a queue, and watch for the banner. Correct the cause on the ClickHouse server if you can: the lines that wait are then stored. A new password or address in Flowmon's own settings needs a restart, which loses them.

## Journal (Podman servers and systemd hosts)

A **Journal** Data Source receives a systemd journal from `systemd-journal-upload`, which ships with systemd. It takes the journal of a Podman server with its quadlets, containers and systemd units, with every field of every entry. The uploader remembers how far it got, and Flowmon drops lines it has stored already, so a restart of either side or an outage doubles nothing. It loses nothing either, except lines that still wait in Flowmon's memory when Flowmon stops while the [Log Store is down](#when-the-log-store-is-down).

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
- Known limit: an entry counts as stored once the write queue has it, and the uploader is then told `202`. The queue is in memory, so an entry in it is lost if Flowmon stops before the Log Store has taken it, or if it is one the Log Store can't store. [When the Log Store is down](#when-the-log-store-is-down) has the details.

### Check it works

```sh
curl -i -X POST https://flowmon.lan/journal/<the key>/upload \
  -H "Content-Type: application/vnd.fdo.journal" --data-binary $'MESSAGE=hello\n\n'
```

`202` means the key and address are right. `401` is a wrong key. The line shows under **Sources** as "Last line received" and in the log search.

## Syslog (routers, NAS boxes and other devices)

A **Syslog** Data Source receives syslog from anything that only speaks syslog: routers, switches, access points, NAS boxes, and Docker's `syslog` log driver. Flowmon listens on ports of its own, apart from the web port, over UDP, TCP and TLS. Each can be switched on or off.

Send over TCP or TLS where the device can. UDP has no acknowledgement, so a burst, a busy network or a restart of Flowmon loses lines without anyone noticing. TCP and TLS slow the sender down instead of dropping.

### Add the Data Source

1. On **Sources → Logs**, choose **Add Syslog** and name it after the sender or the group of senders, for example "Routers".
2. **Allowed senders** is required: the addresses and networks Flowmon accepts lines from, such as `192.168.88.1, 192.0.2.0/24`. Anything else is counted and dropped, never stored. The row shows the count as a warning, with the latest address that was turned away.
3. Choose the listeners. UDP and TCP are on by default at port 5514, and TLS is off, at 6514. A source you added with an older version keeps the ports it had. Two Syslog Data Sources can't use the same port and protocol.
4. Set the **time zone of senders** if your devices don't use Flowmon's own zone (see below).

The row's health is **Last line received** and how many lines arrived in the last minute. A Data Source whose port can't be bound (taken, or needing privileges) shows the error as **Failing** and tries again every 15 seconds. The other listeners keep working, and the row stays Failing until every listener is up.

Flowmon takes no key for syslog, because the protocol has none. The allowlist is the only gate, and **a UDP sender's address can be forged by anyone who can reach the port**. List only networks you trust, keep the port closed to the internet, and use TLS for devices across a network you don't trust. Each Log Line records the address it came from (the **sender**), so you can see what a line claimed to be against where it came from.

### Ports and Docker

Port 514 is below 1024, so the program that binds it needs privileges. Flowmon's image runs as an unprivileged user (UID 10001), and nothing here uses `sudo` or changes capabilities on the host. Pick one:

- **A high port.** Leave the Data Source's ports at `5514` (UDP and TCP) and `6514` (TLS) and point the devices at those. Nothing else is needed, and it works with the host networking of the example `compose.yaml`. Devices that can't change the port need one of the next two.
- **A port mapping** (Docker's bridge network, not host networking). Flowmon listens on `5514` inside the container and Docker publishes it as `514`:

  ```yaml
  services:
    flowmon:
      image: ghcr.io/jkop-xyz/flowmon:latest
      ports:
        - "8080:8080"
        - "514:5514/udp"
        - "514:5514/tcp"
        - "6514:6514/tcp"
      volumes:
        - flowmon-data:/data
  ```

  Publishing a UDP port can show the Docker gateway as the sender on some setups (rootless Docker or Podman). Send a test line and check the **Sender** column on the Logs page. If it isn't the device's address, the allowlist can't tell senders apart: use host networking with a high port instead.
- **CAP_NET_BIND_SERVICE** on a container that listens on 514 itself, as with host networking. Add the capability with `cap_add: [NET_BIND_SERVICE]`. Docker grants a capability to the container's bounding set, and an unprivileged process doesn't get it as an effective capability from that alone, so Flowmon's default user still can't bind. The container has to run as root (`user: "0:0"`, ideally with `cap_drop: [ALL]` before the `cap_add`) or have the host lower `net.ipv4.ip_unprivileged_port_start` to 514 (a host setting you change yourself). The port mapping or a high port avoids both.

  These container notes follow Docker's documentation. They were not tried here: no container runtime was used for this feature, and the tests listen on high ports.

### TLS

With **Listen on TLS** on and no certificate file, Flowmon makes a self-signed certificate (ECDSA P-256, valid for 5 years, for `localhost`, the host name and the host's addresses) the first time it starts, in `/data/syslog/<data source ID>/cert.pem` with its key `key.pem` beside it (mode 0600). Flowmon looks at it once a minute and makes a new one when less than 30 days are left, with no restart, so the senders then need the new certificate. Copy `cert.pem` to a sender that checks the server's certificate, for example Docker's `syslog-tls-ca-cert`.

To use your own certificate, set **TLS certificate file** and **TLS key file** to PEM paths that Flowmon can read inside its container. Flowmon reads them again when either file changes (checked once a minute), so a renewal by an ACME client in place takes effect without a restart. If the new files can't be read, it keeps the certificate in use and logs why. Flowmon doesn't ask senders for a certificate.

### Setting up the senders

In every example the Flowmon host is `192.168.88.2`. Check the options against your device's version: vendors rename them.

**MikroTik RouterOS.** Add a remote action, and one rule that sends everything except the detail:

```
/system logging action add name=flowmon target=remote remote=192.168.88.2 remote-port=5514 bsd-syslog=yes
/system logging add action=flowmon topics=!debug,!packet
```

Newer versions of RouterOS 7 have `remote-log-format=syslog` instead of `bsd-syslog=yes`. RouterOS sends this format over UDP.

- **Leave topics out with `!`, in the same rule.** To send everything but DNS and DHCP lines as well: `topics=!debug,!packet,!dns,!dhcp`. Remove other rules that use this action, or their lines arrive twice.
- **Don't list several severities in one rule.** A rule matches only lines that have all of its topics, so `topics=info,warning` sends nothing. The router's own log still shows the lines, because it has rules of its own. To send only some severities, add one rule for each: `topics=warning`, `topics=error`, `topics=critical`.
- **`regex` and `prefix` don't choose topics.** `regex` (in newer versions of RouterOS 7) keeps the lines whose message matches it, for example `topics=firewall regex="dst-port=22"`. `prefix` only adds text in front of the message.
- **Keep the BSD syslog format.** With it a line carries a time and the router's identity. Without it, RouterOS sends no time and no host: Flowmon then stores the line at the time it arrived, with the sender's address as the host.
- **Keep `!debug` and `!packet`** unless you are looking for something. They write several lines for every DNS query or packet. Lines you no longer want can be deleted on the Logs page (see [Deleting lines](#deleting-lines)).

The topics become the app (the first topic) and the field `topics`, and give the severity when the line has no other.

**UniFi.** In the Network application, under **Settings → System → Control Plane → Remote Logging**, enable remote syslog and enter Flowmon's address and port. UniFi sends over UDP. Access points and switches write their host as `model,mac,firmware`; Flowmon keeps the model as the host and the other parts as the fields `unifi_mac` and `unifi_firmware`.

**OpenWrt.** In LuCI under **System → System → Logging**, set the external log server and port, or on the command line:

```sh
uci set system.@system[0].log_ip='192.168.88.2'
uci set system.@system[0].log_port='5514'
uci set system.@system[0].log_proto='tcp'
uci commit system
/etc/init.d/log restart
```

**pfSense.** Under **Status → System Logs → Settings**, tick **Enable Remote Logging**, enter `192.168.88.2:5514` as a remote log server and choose the contents to send. The default BSD format has no host after the time on some versions: the host is then the sender's address. pfSense sends over UDP on versions without a protocol choice.

**OPNsense.** Under **System → Settings → Logging → Targets**, add a target with transport `UDP`, `TCP` or `TLS`, the host and port. Tick **RFC 5424** to send the newer format with structured data, which Flowmon turns into fields (`meta.sequenceId`). For TLS, add a certificate if the target needs one.

**Synology DSM.** In **Log Center → Log Sending**, tick **Send logs to a syslog server**, enter the server, port and protocol (UDP, TCP or TLS) and choose the format, **BSD (RFC 3164)** or **IETF (RFC 5424)**. Flowmon reads both: the log category (`Connection`, `System`) is the app.

**Docker's `syslog` log driver.** For one container:

```sh
docker run --log-driver syslog \
  --log-opt syslog-address=tcp://192.168.88.2:5514 \
  --log-opt tag="{{.Name}}" \
  myimage
```

or for all containers in `/etc/docker/daemon.json`, then restart Docker:

```json
{
  "log-driver": "syslog",
  "log-opts": { "syslog-address": "tcp://192.168.88.2:5514", "tag": "{{.Name}}" }
}
```

`syslog-address` can be `udp://`, `tcp://` or `tcp+tls://` (with `syslog-tls-ca-cert`). Docker's default tag is the container's short ID: Flowmon puts a tag that is a 12 or 64 character ID, or starts with `docker/`, in the **container** column with the app `docker`. With a `tag` of your own, as above, the tag is the app. `syslog-format` can be `rfc3164` (the default), `rfc5424` or `rfc5424micro`.

### What Flowmon does with a line

- **RFC 5424** (`<PRI>1 time host app procid msgid [structured data] message`): the host, app and time are as sent, the process ID is the field `pid` and the message ID the field `msgid`. Each structured data parameter is a field named `<SD-ID>.<name>`, such as `exampleSDID@32473.iut`. A byte order mark before the message is removed.
- **RFC 3164** (`<PRI>Mmm dd hh:mm:ss host tag[pid]: message`) and what devices make of it: a time with a year or fractions, an RFC 3339 time, no host, no time, and no space after the colon all work. A line that has a time but no host (pfSense, OpenWrt in some setups) gets the sender's address as its host.
- **`facility`** (`user`, `daemon`, `local0` and so on) is a field of every line that has a PRI. The severity comes from the PRI, and a line without one is `notice`.
- **A line that isn't syslog**, or that can't be read, is stored whole as its message, with the sender's address as its host and the time it arrived. It is never dropped.
- **Times.** RFC 3164 times have no year and no zone. Flowmon takes the latest year that doesn't put the time more than a day ahead, and reads the time in the Data Source's **time zone of senders**, or Flowmon's own zone when that is empty. A container usually runs in UTC, so name the zone of your devices if they run on local time; otherwise their lines are filed hours early or late. A line without a time is filed at the time it arrived. Like every log Data Source, a time older than the log retention, or more than a day ahead, files the line at its arrival and keeps the sender's time in the field `sender_time`.
- **Size.** A message is cut at 64 KiB and gets the field `flowmon_cut`. Invalid UTF-8 becomes `�`, and NUL bytes anywhere in the message are removed. A line keeps at most 64 fields: structured data parameters past that are dropped, and names (128 bytes) and values (2 KiB) are cut, with a note in the field `flowmon_cut`.
- **TCP and TLS framing** is chosen per message: `<length> <message>` (octet counting) or a message ending in a line feed (RFC 6587). A sender can mix them.
- Any Data Source key shaped like `flm_...` in a line is replaced before storing, as for every log Data Source.

### Rate limit and what is dropped

**Lines per second per sender** (10,000 by default) stops one noisy device from filling the Log Store. A sender is an address, shared by all its connections and protocols.

- **UDP** lines over the limit are dropped and counted. UDP has nothing to slow down.
- **TCP and TLS** are read more slowly, so the sender's own buffer holds the rest. The same happens while the Log Store's write queue is full: Flowmon stops reading until it has room, and the row says that senders are being slowed down. A sender that keeps a buffer loses nothing.
- If the queue is full (or the Log Store is unavailable) a UDP line is refused and counted, since it can't wait.
- A new TCP or TLS connection has 15 seconds to send its first valid line; it is closed if it doesn't.
- Flowmon holds at most 256 connections open per Data Source, 32 per network (a /24 for IPv4, a /64 for IPv6) and 16 per sender address, and closes a connection that has sent nothing for 30 minutes.
- At the per-address limit, a new connection from that sender closes the sender's own longest-idle connection. At the per-network and per-Source limits, Flowmon first closes the oldest connection that has not sent a valid line. If every connection has, it closes the longest-idle connection of a sender holding more connections there than the new sender would; the most recently connected such sender gives one up. If no sender holds more, the new connection is refused. A sender's established connections are not closed for senders that hold no more than it does. A sender whose closed connections are still ending has its new connections refused for a moment.

The Sources page shows each count as a warning on the row, since the Source last started: lines outside the allowlist (datagrams and connections), UDP lines over the limit, UDP lines refused, and connections closed to make room.

### Check it works

From a machine on the allowlist, with `logger` from util-linux or `ncat`:

```sh
logger --server 192.168.88.2 --port 5514 --udp --rfc5424 --tag test "hello from UDP"
logger --server 192.168.88.2 --port 5514 --tcp --rfc5424 --tag test "hello from TCP"
printf '<14>Dec  9 10:15:01 myrouter test: hello from ncat\n' | ncat 192.168.88.2 5514
```

The row on **Sources** then shows "Last line received". If it says "Nothing yet", check that the Data Source is on, that the sender's address is in **Allowed senders** (a warning on the row counts what was turned away), and that no firewall blocks the port.
