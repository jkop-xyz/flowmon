# Logs

Flowmon keeps the logs of your servers and apps in its Log Store, apart from Flows (ADR 0008). Each sender is a Data Source on the Sources page, under **Logs**. Sending uses the Data Source's own key, not a user's API token, so disabling a user never stops log shipping. Only Admins and Operators can read logs, because logs often hold secrets and personal data.

Log lines are kept for the log retention (30 days unless changed under **Settings → Retention**, or `FLOWMON_RETENTION_LOGS`).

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
2. Flowmon shows the full address once, with the key as its last part: `https://flowmon.lan/journal/flm_...`. Copy it now; the key is sealed and can't be shown again. **Rotate key** makes a new one and the old one stops working at once.

`systemd-journal-upload` can't send a header, so the key can't be a Bearer token as it is for OTLP. It is in the address instead. Flowmon never writes the address to its own logs or answers, but a reverse proxy in front of it may log request paths. Keep the key out of the proxy's access log (or switch that log off for `/journal/`), and use HTTPS if the key crosses a network you don't trust. A TLS client certificate would keep the key out of the URL, but Flowmon takes plain HTTP and leaves TLS to a proxy, so it can't check one.

### On the Podman server

1. Install the uploader. It is in the package `systemd-journal-remote` on Fedora, RHEL, Debian and Ubuntu.

   ```sh
   sudo dnf install systemd-journal-remote
   ```

2. Point it at Flowmon in `/etc/systemd/journal-upload.conf`. The uploader adds `/upload` itself.

   ```ini
   [Upload]
   URL=https://flowmon.lan/journal/<the key>
   ```

   For plain HTTP on Flowmon's own port, use `http://flowmon.lan:8080/journal/<the key>`.

3. Enable the service. It keeps its place in `/var/lib/systemd/journal-upload/state`.

   ```sh
   sudo systemctl enable --now systemd-journal-upload
   sudo systemctl status systemd-journal-upload
   ```

The row on **Sources** then shows "Last line received". If it stays at "Nothing yet", the status output says why: a `401` is a wrong key, and a connection error is the address or a firewall.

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
- If the lines of a rootless container never arrive in Flowmon although `journalctl` shows them, run `sudo systemd-journal-upload --url=... --user` once by hand to see whether the uploader can read them.

This part was not tried on a live rootless host: Flowmon's tests send synthetic journal files made with `systemd-journal-remote`.

A rootless quadlet's lines carry both `_SYSTEMD_USER_UNIT` (`web.service`) and `_SYSTEMD_UNIT` (`user@1000.service`). Flowmon shows the user unit as the unit and keeps the other as a field.

### Docker hosts

Docker can log to the journal too, with the `journald` log driver. Set it for one container with `docker run --log-driver=journald ...`, or for all in `/etc/docker/daemon.json`:

```json
{ "log-driver": "journald" }
```

Restart Docker. New containers then log with `CONTAINER_NAME` and `CONTAINER_ID`, and the same uploader sends them. `docker logs` keeps working.

### What Flowmon does with an entry

- `_HOSTNAME` is the host, `SYSLOG_IDENTIFIER` the app, `CONTAINER_NAME` the container, `MESSAGE` the message and `__REALTIME_TIMESTAMP` the time. `PRIORITY` is the severity: it is already the syslog scale.
- Every other field is kept under its journal name. Journal internals that say nothing to a reader (`_BOOT_ID`, `_MACHINE_ID`, the monotonic timestamp, `_CAP_EFFECTIVE`, `_SELINUX_CONTEXT`, `_SYSTEMD_INVOCATION_ID`) are left out. `__CURSOR` is kept.
- Binary fields are safe. A value that holds a newline is kept as it is. A value that isn't text is stored as `base64:` and the bytes in base64. A message that isn't text is shown with replacement characters, and its exact bytes stay in the field `MESSAGE`.
- A value over 1 MiB, an entry over 4 MiB, or more than 1024 fields in an entry are cut, and the field `flowmon_cut` names what was cut. Flowmon never refuses an entry for its size, because the uploader would then send it again for ever.
- As for OTLP, a line older than the log retention or a day ahead is filed at the time Flowmon received it, with the sender's time in `sender_time`.

### No lost lines, no doubled lines

- The uploader keeps its place until Flowmon answers `202`. It resends the batch if it got no answer, so Flowmon has to drop what it has already stored.
- Flowmon does that with `__CURSOR`: for each journal it remembers the furthest sequence number and the latest time it stored, and drops an entry at or before both. Those come from the lines in the Log Store, which keep their cursor, so a Flowmon restart rebuilds them from its last 5,000 lines of that source. No extra state is kept, and it holds one small entry per journal, however many lines there are. A server restored from a backup repeats sequence numbers but not times, so its lines are not dropped.
- When the Log Store's write queue is full, Flowmon answers `503` with `Retry-After`. The uploader keeps its place and sends the batch again later.
- While Flowmon is stopped, the uploader gets connection errors, keeps its place, and sends everything when Flowmon is back.
- A request can legitimately be a whole backlog, because the uploader sends all it hasn't sent in one request. Flowmon reads it as it streams in and queues it a thousand lines at a time. A request that brings more than 1 GiB of new entries is answered `413` after the first 1 GiB is stored, and the next attempt carries on.
- Entries without a `__CURSOR` can't be deduplicated and are always stored.

### Check it works

```sh
curl -i -X POST https://flowmon.lan/journal/<the key>/upload \
  -H "Content-Type: application/vnd.fdo.journal" --data-binary $'MESSAGE=hello\n\n'
```

`202` means the key and address are right. `401` is a wrong key. The line shows under **Sources** as "Last line received" and in the log search.
