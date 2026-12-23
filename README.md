<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
    <img src="docs/images/logo-light.svg" alt="Flowmon" width="268" height="64">
  </picture>
</p>

<p align="center">
  <b>See where your home or lab network's traffic goes, which device sent it, and what it was for.</b>
</p>

<p align="center">
  <a href="https://github.com/jkop-xyz/flowmon/actions/workflows/ci.yml"><img src="https://github.com/jkop-xyz/flowmon/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/jkop-xyz/flowmon/releases/latest"><img src="https://img.shields.io/badge/release-latest-2563eb" alt="Latest release"></a>
  <a href="https://github.com/jkop-xyz/flowmon/pkgs/container/flowmon"><img src="https://img.shields.io/badge/image-ghcr.io%2Fjkop--xyz%2Fflowmon-0f766e?logo=docker&logoColor=white" alt="Container image"></a>
  <img src="https://img.shields.io/badge/arch-amd64%20%7C%20arm64-57534e" alt="amd64 and arm64">
  <a href="LICENSE"><img src="https://img.shields.io/badge/licence-Apache--2.0-65a30d" alt="Apache-2.0"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/overview-dark.png">
    <img src="docs/images/overview-light.png" alt="The Flowmon Overview: received and sent bytes, Devices, Remote IPs and DNS lookups for the last 24 hours, a bandwidth chart, and the Devices and domains using the line right now">
  </picture>
</p>

Flowmon is a self-hosted dashboard for network traffic and logs. It collects IPFIX and NetFlow from your router (MikroTik first, but any exporter that follows the standard). It puts names on both ends of each Flow: the Device on your side, from its MAC address, and the country, ASN Owner, reverse DNS name and domain on the other. Add AdGuard Home and SNMP, and it shows every DNS lookup and the router's own view of the line. Send it syslog, a systemd journal or OpenTelemetry logs, and it keeps and searches those too.

It is one container with embedded databases. Point your router at it and open the browser.

> [!NOTE]
> Flowmon is mostly written by AI: [Claude](https://claude.com/claude-code), Anthropic's model, through Claude Code. A person decides what to build and tests it on a real network.

## Run it

```sh
docker run -d --name flowmon --network host --stop-timeout 45 -v flowmon-data:/data --restart unless-stopped ghcr.io/jkop-xyz/flowmon:latest
```

1. Open <http://localhost:8080>. The first visit runs setup. Enter the one-time setup token from the logs (`docker logs flowmon`), choose where accounts and settings live (built-in SQLite, or your own PostgreSQL), and create the admin account.
2. Point your router's flow export at the host on UDP port 2055 or 4739. For a MikroTik, follow [docs/mikrotik-setup.md](docs/mikrotik-setup.md). The same guide is in the app, linked from the Sources page.
3. Approve the new Exporter on the Sources page. Until you approve it, Flowmon keeps its Templates and drops its Flows.

Version 2.7 needs no ClickHouse. Flows and logs stay in the built-in DuckDB unless you move them, and [docs/clickhouse.md](docs/clickhouse.md#when-clickhouse-is-worth-it) says when a move is worth it.

You can also run it with [`compose.yaml`](compose.yaml) or the Podman Quadlet in [`deploy/podman/`](deploy/podman). [docs/deploy.md](docs/deploy.md) explains both, plus host networking, the UDP buffer setting, backups and updates.

> [!IMPORTANT]
> You can't undo an update by starting the older image. Back up `/data` before you update, or pin a version's tag, such as `:2`, instead of `latest` ([how](docs/deploy.md#updating)).

Forgot the admin password? Run `docker exec -it flowmon flowmon admin reset-password admin`. Lost both the authenticator app and the recovery codes? Run `docker exec -it flowmon flowmon admin reset-2fa admin`.

## What it does

### See your network

- Receives IPFIX, NetFlow v9 and NetFlow v5 over UDP, including biflows (RFC 5103) and sampled exports, which are scaled up and marked as estimates.
- Gives every Flow a Direction (inbound, outbound, internal or transit) from the router's Interface Roles or your Local Networks. [Internal Exporters](docs/internal-exporters.md), such as a hypervisor, add the traffic the router can't see without counting anything twice.
- The Overview shows bandwidth, the Devices and domains using the line right now, and the line's load from the router's own counters. A world map and top lists show countries, ASN Owners, Remote IPs and Service Ports, also for ranges older than raw retention.
- The Flow Explorer filters, sorts and pages raw Flows, groups them by Local Host, Peer, Service or Exporter with sums, and shows every field each Flow arrived with.
- Finds each Flow's Device from the MAC addresses in the record, with vendor names from the IEEE registries. A Device keeps its name when its address changes, and Private Addresses that rotate can be merged into one Device. Host Labels name an address or a whole prefix, such as the `/64` of an IPv6 network.
- Gives each Remote IP its country and ASN Owner from GeoIP, its reverse DNS name, and its registration details from RDAP. Domain Attribution matches Flows to the domains that were looked up.
- Collects AdGuard Home's query log: every lookup, which Device asked, and what was blocked.
- Polls the router and other devices over SNMP v3 or v2c each minute: interface traffic, errors and status, device health, and ARP and IPv6 neighbor tables. Reconciliation compares the router's counters with the bytes in Flows.
- The [search box](docs/search.md) (`Ctrl+K` or `/`) goes straight to a Device, Local Host, Remote IP, Exporter or domain from an address, a MAC or a name.

<table>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/devices-dark.png">
        <img src="docs/images/devices-light.png" alt="Devices: the busiest Devices of the last 7 days with their names, addresses, last seen and bytes received and sent">
      </picture>
      <p align="center"><b>Devices</b>, by MAC address or by Host Label prefix</p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/device-dark.png">
        <img src="docs/images/device-light.png" alt="A Device page: its name, MAC address and vendor, the addresses it used, and the ASN Owners and domains it reached for the first time">
      </picture>
      <p align="center">A <b>Device</b> with its addresses and first-time contacts</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/remote-dark.png">
        <img src="docs/images/remote-light.png" alt="Remote IPs: the busiest addresses on the internet side with country, ASN Owner, bytes and the number of Local Hosts">
      </picture>
      <p align="center"><b>Remote IPs</b> with country and ASN Owner</p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/dns-dark.png">
        <img src="docs/images/dns-light.png" alt="DNS: lookups and blocks over 24 hours, with the lookup count, the block rate and the Local Hosts asking">
      </picture>
      <p align="center"><b>DNS</b> lookups and blocks from AdGuard Home</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/flows-dark.png">
        <img src="docs/images/flows-light.png" alt="The Flow Explorer: raw Flows with filters by Local Host, Remote IP, domain, ASN, country, protocol, port and Direction">
      </picture>
      <p align="center">The <b>Flow Explorer</b>: every raw Flow, filtered and sorted</p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/search-dark.png">
        <img src="docs/images/search-light.png" alt="The search box open over the Overview, listing the Devices that match 192.168.88 and a link to search the logs for it">
      </picture>
      <p align="center">The <b>search box</b> finds Devices, addresses and names</p>
    </td>
  </tr>
</table>

### Get told when something happens

- Rules watch for a new Device, Flows that stop, a failing Data Source, DNS that goes around AdGuard Home, a busy line, and Log Lines that match a filter. The Rules that report a Device's first contact with a new ASN Owner, country, Registrable Domain or inbound Service Port start off.
- Channels deliver to ntfy, email, Discord, Telegram, Gotify or a signed webhook. A Rule tells Channels, users, or both.
- Reports send a summary on a schedule, such as last week's WAN usage and the busiest Devices every Monday.
- Activity lists every Event, sent or not. Each Event links to its cause, such as the Device, and to the Diagnostics log around it.

See [docs/notifications.md](docs/notifications.md) for each Channel's settings, the Rules, the Message Templates and the webhook body.

<table>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/notifications-activity-dark.png">
        <img src="docs/images/notifications-activity-light.png" alt="Activity: a Data Source that failed and recovered and a burst of error log lines, each sent to an ntfy Channel and linked to its cause">
      </picture>
      <p align="center"><b>Activity</b>: every Event, with links to its cause</p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/notifications-rule-dark.png">
        <img src="docs/images/notifications-rule-light.png" alt="Notifications, Rules tab: the built-in Rule that watches each Data Source's log lines for errors, switched on, with an ntfy Channel as its Recipient and a one-hour cooldown">
      </picture>
      <p align="center">A <b>Rule</b> with its Recipients</p>
    </td>
  </tr>
</table>

### Collect logs

- The Logs page searches Log Lines by time, severity, host, app, unit, container and text, with a Live tail. An address in a line links to its Local Host or Remote IP page and to the Flows around that time.
- Log senders are Data Sources: [syslog](docs/logs.md#syslog-routers-nas-boxes-and-other-devices) over UDP, TCP or TLS, a [systemd journal](docs/logs.md#journal-podman-servers-and-systemd-hosts) from `systemd-journal-upload`, and [OTLP logs](docs/logs.md#otlp-logs-stalwart-and-other-opentelemetry-apps) from Stalwart and other OpenTelemetry apps.
- [Diagnostics](docs/logs.md#diagnostics-system-logs) shows Flowmon's own logs to Admins, with secrets masked. An Admin can change the Log level for 15 minutes, an hour or until restart.
- A "Log lines match" Rule notifies when lines that match a filter arrive faster than a limit. The [log search API](docs/log-search.md) gives scripts the same searches.

<table>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/logs-dark.png">
        <img src="docs/images/logs-light.png" alt="The Logs page: Log Lines from a syslog Data Source with time, severity, host, Device, app and message, and filters above them">
      </picture>
      <p align="center"><b>Logs</b> from your servers, routers and apps</p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/system-logs-wide-dark.png">
        <img src="docs/images/system-logs-wide-light.png" alt="Settings, Diagnostics (formerly System logs): the Log level setting above Flowmon's own log lines, with severity, component and message">
      </picture>
      <p align="center"><b>Diagnostics</b>: Flowmon's own logs, in Settings</p>
    </td>
  </tr>
</table>

### Share it with others

- Users have one of three roles. A Viewer reads. An Operator also names Devices, mutes Events, changes Rules and reads logs. An Admin also manages Sources, Channels, settings and users.
- [Single sign-on](docs/sso.md) works with any OpenID Connect provider, such as Authentik, Keycloak or Pocket ID, and can take roles from groups.
- [Two-factor sign-in](docs/two-factor.md) protects password logins with authenticator app codes and recovery codes.
- [API tokens](docs/api-tokens.md) let scripts, Home Assistant and Grafana call the API, with no more rights than their user has.
- The audit log in Settings records every change, each sign-in and each failed one: who did it, from where, and what changed.
- Each user chooses which Overview sections show, and in what order.

### Scale up storage

- Flows, Rollups and DNS Queries live in the Flow Store, and logs in the Log Store, each in an embedded DuckDB under `/data`. Each kind of data has its own retention, and a disk budget can cap each store.
- [ClickHouse](docs/clickhouse.md) can hold the Flow Data, the Log Store, or both. Flowmon moves a store to ClickHouse and back while it keeps collecting.
- Accounts and settings live in the App Store: built-in SQLite or your own PostgreSQL.
- Online Flow Store backups, `/metrics` for Prometheus, and collector health with kernel drop counts are built in. One image runs on `linux/amd64` and `linux/arm64`.

<table>
  <tr>
    <td colspan="2">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/sources-dark.png">
        <img src="docs/images/sources-light.png" alt="The Sources page: tabs for Exporters, AdGuard Home, SNMP devices, Journal, OTLP logs and Syslog, with the collector's health and one approved Exporter">
      </picture>
      <p align="center">The <b>Sources</b> page: Exporters and every Data Source in one place</p>
    </td>
  </tr>
</table>

<sub>Screenshots use generated data.</sub>

## How it works

```mermaid
flowchart LR
  router["Router and other Exporters"] -- "IPFIX / NetFlow over UDP" --> collector
  adguard["AdGuard Home"] -- "query log" --> sources
  snmp["SNMP devices"] -- "counters, neighbors" --> sources
  senders["Servers, routers and apps"] -- "syslog, journal, OTLP" --> sources
  subgraph flowmon["Flowmon"]
    collector["Collector"] --> flowstore[("Flow Store<br/>DuckDB or ClickHouse")]
    sources["Data Sources"] --> flowstore
    sources --> logstore[("Log Store<br/>DuckDB or ClickHouse")]
    enrich["GeoIP, reverse DNS, RDAP"] --> flowstore
    flowstore --> ui["Web UI and API"]
    logstore --> ui
    appstore[("App Store<br/>SQLite or PostgreSQL")] --> ui
    flowstore --> rules["Rules"]
    logstore --> rules
  end
  ui --> browser["Browser"]
  ui --> prometheus["Prometheus /metrics"]
  rules --> channels["ntfy, email, chat, webhooks"]
```

The Flow Store holds Flows, Rollups, DNS Queries and Interface Counters, and the settings and state that go with them, such as Exporters and Data Sources. The Log Store holds Log Lines, Flowmon's own included. The App Store holds users, API tokens, the audit log, and the names you give Devices, hosts and Service Ports. [docs/adr/](docs/adr) records why the data is split this way.

## Documentation

| | |
|---|---|
| [Running Flowmon](docs/deploy.md) | Docker, Podman, host networking, GeoIP, reverse DNS, AdGuard Home, backups and updates |
| [Configuration](docs/configuration.md) | Every environment variable, storage engines, SNMP and Reconciliation, supported exports, debug capture |
| [MikroTik setup](docs/mikrotik-setup.md) | Traffic Flow, Interface Roles and SNMP on RouterOS |
| [Internal Exporters](docs/internal-exporters.md) | Adding a hypervisor's traffic without counting anything twice |
| [Search](docs/search.md) | What the search box understands, and its API |
| [Notifications](docs/notifications.md) | Channels, Rules, Message Templates, Reports, users as Recipients, the webhook body and its signature |
| [Logs](docs/logs.md) | The Logs page, Settings > Diagnostics, and sending syslog, a journal or OTLP logs |
| [Log search API](docs/log-search.md) | The routes behind the Logs page, for scripts |
| [ClickHouse](docs/clickhouse.md) | When ClickHouse is worth it, running it next to Flowmon, and moving data there and back |
| [Single sign-on](docs/sso.md) | Sign in with Authentik, Pocket ID, Keycloak or another OpenID Connect provider, with roles from groups |
| [Two-factor sign-in](docs/two-factor.md) | Authenticator app codes and recovery codes for password logins, and the way back in after losing both |
| [API tokens](docs/api-tokens.md) | Personal tokens for scripts, Home Assistant and Grafana, and what they can do |
| [API changes in 2.8](docs/api-changes-2.8.md) | Routes, fields and answers that change in 2.8, for scripts written against 2.7 |
| [Glossary](GLOSSARY.md) | What Flow, Exporter, Local Host, Device and the other terms mean here |

Flowmon receives flows over UDP only. IPFIX over SCTP may come later ([#28](https://github.com/jkop-xyz/flowmon/issues/28)). IPFIX over TCP and RFC 6313 structured lists aren't planned.

## Develop

You need Go 1.27 and Node 26.

```sh
make build        # build the UI, then bin/flowmon with the UI embedded
make test         # Go vet and tests, frontend lint
make dev          # run the server on :8080
cd web && npm run dev   # UI with hot reload on :5173, proxying /api to :8080
go run ./internal/devtools/sendipfix -addr 127.0.0.1:4739   # synthetic MikroTik-like IPFIX
go run ./internal/devtools/sendipfix -addr 127.0.0.1:2055 -version 9   # the same as NetFlow v9 (or -version 5)
go run ./internal/devtools/fakeadguard   # a fake AdGuard Home on 127.0.0.1:3001 (admin / admin)
```

Captures of real exporters (`.pcap`, from tcpdump or `FLOWMON_DEBUG_CAPTURE`) go in [`internal/collector/testdata/captures/`](internal/collector/testdata/captures). `go test ./internal/collector` decodes each one and checks that every record becomes a Flow with the times the exporter gave.

The design lives in [`GLOSSARY.md`](GLOSSARY.md) (the domain language) and [`docs/adr/`](docs/adr) (the decisions and why they were made).

## Licence

[Apache-2.0](LICENSE). Flowmon uses GeoIP data from MaxMind GeoLite2 (downloaded with your own licence key) or [DB-IP](https://db-ip.com) Lite (CC BY 4.0, attribution shown in the UI), or files you provide; see [docs/deploy.md](docs/deploy.md#geoip-databases). Neither is bundled in the image. The world map uses [Natural Earth](https://www.naturalearthdata.com) shapes (public domain) via world-atlas.
