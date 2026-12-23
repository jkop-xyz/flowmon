# Flowmon

A self-hosted dashboard that collects IPFIX flow records from network devices on a home network and shows where traffic goes and who is on the other end.

## Flow collection

**Exporter**:
A network device (typically a MikroTik router) that sends flow records to Flowmon. It is identified by its source address and Observation Domain. Exporters are the first section of the Sources page, with the Data Sources below them.
_Avoid_: Router, source, probe, device

**Pending Exporter**:
An Exporter that has started sending but that the user hasn't approved yet. Its Flows are held, not stored.

**Edge Exporter**:
An Exporter that sits on the boundary between the Local Networks and the internet, such as the main router.

**Internal Exporter**:
An Exporter inside the Local Networks, such as a hypervisor. In totals across Exporters it only contributes Flows between two hosts in the same subnet, by the LAN subnets set when it is approved. That is traffic no Edge Exporter could have seen, so nothing is counted twice. Its other Flows are kept but not counted.

**Interface Role**:
What the user says an Interface connects to: **WAN** (the internet), **LAN** (Local Networks), or **Tunnel** (a VPN whose peers count as Local Hosts). Direction is decided by which way a Flow crosses a WAN Interface.
_Avoid_: Uplink, outside interface, zone

**Classification Mode**:
How an Exporter's Flows are sorted into local and remote. **By interface** uses Interface Roles. **By address** uses Local Networks, for exporters that send no interface information.

**Flow**:
One flow record sent by an Exporter. It describes packets that shared a key (addresses, ports, protocol) between a start time and an end time.
_Avoid_: Connection, session, conversation

**Flow ID**:
The opaque text that names one raw Flow in a link, such as a Flow Explorer link to its detail. It is made from the Flow's Exporter, observation domain, received, start and end times, addresses, ports, protocol and bytes (`flowdata.FlowKey`), the same on every storage engine. Identical Flows share one; it stops finding a Flow when retention drops its day or reprocessing changes it.

**Sampling Rate**:
The share of packets an Exporter counts: at 1 in N it counts one packet in every N, so a Flow's real bytes and packets are about N times what it reported. Flowmon takes the rate the Exporter announces (in its records or Options records), or one set by hand on the Sources page when it announces none, and scales the counts up. The results are estimates, and every chart, list and Flow made of them says so.
_Avoid_: sample ratio, sampling interval (the IPFIX element names vary)

**Template**:
A description an Exporter sends of the field layout of its later Flows. Flows can't be read without it.

**Data Source** _(v2)_:
A configured integration that Flowmon collects from besides Exporters, such as one AdGuard Home instance or one SNMP device. Each has a kind, its own settings and a health status on the Sources page, one of **Healthy**, **Failing**, **Waiting** or **Off**, the same words everywhere (Overview, Rule messages). Kinds sit there under the sections **DNS** (AdGuard Home), **Network** (SNMP), **Enrichment** (what else adds context to Flows) and **Logs** (log lines), below **Flows**, which holds the Exporters. The page header counts Exporters and Data Sources apart, and how many Data Sources fail.
_Avoid_: Integration, plugin, input

**Notification Channel** _(v2)_:
A configured destination for messages: one ntfy topic or one webhook URL. Each has a kind, its own settings, secrets sealed in the Flow Store and a Send test button on the Notifications page.
_Avoid_: Integration, notifier, target

**Event** _(v2)_:
Something that happened, recorded once in the log on the Activity page: a new Device, Flows stopped, a Data Source that failed. An Event has a kind, a subject (usually a Device) and the delivery of its message to each Recipient, with why it was held back or failed.

**Event link**:
The Flowmon page of what caused an Event: the Exporter or Data Source on the Sources page, the Device, the Local Host, or the Overview's WAN load on the window a threshold Rule measured. One table keyed by Event kind decides it, and the Activity page and the message's link both read it. A message's link is built on the Public URL.
_Avoid_: Alert, notification (those are the message, not the record)

**Rule Template** _(v2)_:
A kind of Rule defined in code: the Events it reports, its parameters and how each Event reads. "New Device" and "Flows stopped or resumed" are Rule Templates.
_Avoid_: Rule type, detector

**Report** _(v2)_:
A summary Flowmon sends on a schedule: a name, a schedule (daily, weekly on a day, or monthly on the 1st, on the server's clock), the period it covers (the day, the 7 days or the month before), a list of sections in the order you choose, and Recipients. Email gets the full Report with a chart; other Channels get a short Markdown version.
_Avoid_: digest, newsletter

**Rule** _(v2)_:
A Rule Template with its parameters filled in, its Recipients, a cooldown and an on/off switch. The built-in Rules exist from the first start and can be switched off, not deleted.
_Avoid_: Alert rule, trigger

**Message Template** _(v2)_:
The title and body a message is written from, with placeholders such as `{{.Device.Label}}`. Each Rule Template ships one for each kind of Event, and a Rule can replace the title or the body of any of them.
_Avoid_: Notification text

**Recipient** _(v2)_:
A Notification Channel or a user that a Rule or Report sends to. A user gets messages through the Channels and email address they set on their profile, and gets nothing until they have set one.
_Avoid_: Subscriber, target

**Public URL** _(v2)_:
The address people reach Flowmon at, such as `https://flowmon.example.net`. Messages link to Flowmon pages through it; without one they go without links.
_Avoid_: Base URL, external URL

## Network perspective

**Local Network**:
An address range that the user owns. It defaults to the private (RFC 1918), ULA and link-local ranges, and the user can add more. Flowmon falls back on Local Networks to decide Direction when an Exporter has no WAN Interfaces marked.
_Avoid_: LAN, internal subnet, home network

**Local Host**:
An address inside a Local Network.
_Avoid_: Client, device, internal IP

**Exporter Host**:
A Local Host that stands for an Exporter's own addresses, such as whatever address its WAN Interface has right now. Traffic the router sends or receives itself counts as local through it, and is attributed to the Exporter's own address, so its history doesn't split when a DHCP WAN address changes.
_Avoid_: Router IP, WAN host

**Remote IP**:
An address that is outside every Local Network and does not belong to an Exporter Host.
_Avoid_: External IP, public IP, peer

**Direction**:
The way a Flow crosses the boundary between the local side and the internet, decided by WAN Interfaces first and Local Networks second: **Inbound** (Remote IP to Local Host), **Outbound** (Local Host to Remote IP), or **Internal** (Local Host to Local Host).

**Peer**:
The other end of a Local Host's traffic: a Remote IP, or another Local Host for Internal traffic.
_Avoid_: Counterpart, destination

**Network Total**:
Traffic for the whole network with every byte counted once: received from Remote IPs, sent to Remote IPs, and Internal traffic counted only on the side that sent it.

**Device** _(v2)_:
A piece of hardware on the network, identified by its MAC address, with everything seen from it: the Local Hosts (addresses) it used over time, its traffic, DNS Queries and, through SNMP, where it is connected. A Local Host stays the address-level unit; a Device groups its addresses across DHCP changes and IPv4/IPv6. Its traffic is the traffic with its MAC address, or one merged into it, and the traffic without a MAC address on an address no other Device had in the time range. The Devices list, the Device's page and the Flow Explorer count it the same way.
_Avoid_: Client, host (for the hardware), endpoint, node

**Private Address** _(v2)_:
A randomized MAC address (the "locally administered" bit set), which phones and laptops use per network and may rotate. It has no vendor. A Device on a Private Address can be merged with the Device it was before.
_Avoid_: Random MAC, fake MAC

**Host Name**:
The name shown for a Local Host. A Host Label wins over the reverse-DNS name, and the address is used when there is neither.

**Host Label**:
A name the user gives by hand to a Local Host, or to a prefix so that a host's rotating addresses stay together.
_Avoid_: Alias, nickname

**Service Port**:
The port in a Flow that identifies the service: the well-known port at either end, otherwise the lower of the two.
_Avoid_: Destination port, app port

**Service Name**:
The name shown for a Service Port and protocol, such as `443/tcp https`. A name the user sets wins over the IANA name.

**Interface**:
A port on an Exporter that a Flow entered or left by. It is identified by its name, because interface numbers can change. Flows carry the number, and Flowmon maps it to the name.
_Avoid_: Port (that word is reserved for transport ports)

## Navigation

**Search** _(v2)_:
The box in the top bar (⌘K, Ctrl+K or `/` opens it) that takes an IP, a MAC address, a network or a name and goes to the right page. What was typed is recognised first: an IP in a Local Network opens its Device or Local Host, any other IP its Remote IP page, a MAC address its Device, a network the Flow Explorer filtered to it, and other text lists matching Devices, Local Hosts, Exporters, Data Sources, Registrable Domains, names looked up in DNS and ASN Owners. Answers come from `GET /api/search`, which needs `read`; a result for something only some roles may open, such as Logs, is added by the browser for the roles that hold its permission.
_Avoid_: Command palette, omnibox, global search

**Recent searches**:
The last searches that opened something, kept per user in the browser's own storage, and shown when the search box is empty.

## Enrichment

**IP Enrichment**:
What Flowmon knows about a Remote IP beyond the address itself: country/city, ASN and organisation, reverse DNS name, and registration (RDAP) details. Country and ASN Owner are recorded with each Flow as they were when it arrived. Reverse DNS and registration details are looked up when someone views them.
_Avoid_: Lookup, geo info, whois

**ASN Owner**:
The organisation that announces the autonomous system the Remote IP belongs to, for example "AS15169 Google LLC".
_Avoid_: ISP, provider

**DNS Query** _(v2)_:
One entry from a DNS Data Source's log (AdGuard Home): which Local Host asked for which name, when, whether it was blocked, and the addresses the answer gave.
_Avoid_: Lookup (as a stored thing), request

**Registrable Domain** _(v2)_:
The part of a name that someone registered: the public suffix plus one label (eTLD+1), such as `googlevideo.com` for `r3---sn-5go7yner.googlevideo.com`. Lists and charts group by it; Flows keep the full name.
_Avoid_: Root domain, base domain, site

**Domain Attribution** _(v2)_:
The name a Flow is given from a DNS Query: the most recent lookup by the same Local Host, within 24 hours before the Flow, whose answer contained the Flow's Remote IP. Fixed when the Flow is stored, like its GeoIP data.

## Trust

**Reconciliation**:
A comparison of the bytes an Exporter reported in Flows with the bytes its own interface counters show over the same period. A large difference means traffic is missing or counted twice.

**Interface Counters** _(v2)_:
Per interface and minute, from SNMP: bytes, packets, errors, discards and up/down status, for every interface of every SNMP Data Source.

**Device Health** _(v2)_:
A device's own state from SNMP, sampled each minute: uptime, CPU, memory, and where the device reports them, temperature and voltage.
_Avoid_: Metrics, stats

## Storage

**Raw Flow Retention**:
How long individual Flows are kept so they can be drilled into.

**Rollup**:
Traffic totals per time bucket (minute or hour), grouped by a fixed set of dimensions. Totals are always seen from the Local Host: bytes and packets received, and bytes and packets sent. Charts and history are built from Rollups.
_Avoid_: Aggregate, summary, stats

**Top Remote IPs**:
A Rollup that keeps the busiest Remote IPs per Local Host, ranked by bytes and by Flow count. The rest are summed into an "other" row, so it still adds up to the total.

**Watermark**:
The point in time, per Exporter, after which no more Flows are expected for a time bucket. It is the Exporter's longest Flow duration plus a margin.

**Domain Rollup** _(v2)_:
Traffic totals per time bucket (minute or hour) by Local Host or Device and Registrable Domain, kept apart from the Rollups so the domain dimension doesn't multiply their size.

**Flow Data**:
A code term, never shown to users, who see "Flow Store". The Flow Store's bulk data: raw Flows, Rollups, Domain Rollups, Top Remote IPs, DNS Queries, Interface Counters, Device Health readings, SNMP hours and first-seen records. Kept in day partitions (or, for what has no day, in Sets) behind the `flowdata` interface, so an engine other than the embedded DuckDB can hold it. Everything else the Flow Store keeps is **state**: Exporter decisions, Data Sources, settings, Devices and their addresses, Host Labels, interfaces, neighbors and the notification tables. State always stays in the local DuckDB file.
_Avoid_: Flow Store (for the bulk data alone), bulk store

**Day operation**:
One of `ExportDay`, `ImportDay`, `CountDay`, `DropDay` and `ReplaceDay`: what Flow Data offers per UTC day of a table. Retention, reprocessing and the disk cap use only these.

**Set** _(code term)_:
Flow Data that has no day: ASN Owner names, first-seen records and markers (how far Domain Rollups are built). A move between engines copies every Table's days and then every Set with `ExportSet` and `ImportSet`. Retention and the disk cap never drop a Set.

**Partial row** _(code term)_:
A Rollup, Domain Rollup, Interface Counter, Device Health hour or SNMP hour row that one write batch adds for a key that other batches also add to. Reads sum them, so a total is exact at any time. `Compact` merges them into one row per key, and on ClickHouse the server merges them in the background as well.

**Staging table** _(code term)_:
A scratch table, one per table per running Flowmon (`stg_<instance>_<table>` on ClickHouse), that a day or a Top Remote IPs period is built in before it is swapped in for the live day's partition in one step, so readers see the old day or the new one and a failed build leaves the old one. A crash can leave one behind; the owner drops them at start.

**Owner row** _(code term)_:
A ClickHouse engine's claim on its database: a row its Flowmon refreshes every few seconds (the heartbeat). The earliest live claim owns the database, and a second Flowmon is refused, because an engine keeps counters and caches in its process that a second writer would corrupt (ADR 0010).

**Storage engine** _(clickhouse)_:
What holds a store's data. DuckDB is built in and is the default; ClickHouse is the only external one. Each external engine is a package that registers its name, its connection fields (which are secret) and a `Ping`; the settings card builds its form from that.
_Avoid_: Database (that is the App Store's word), backend

**Connection** _(clickhouse)_:
The settings for reaching one server of an external Storage engine: host, port, database, user, password and TLS for ClickHouse. Kept in the Flow Store's local state with secrets sealed by `secret.key`, or set by `FLOWMON_<ENGINE>_*` variables, which win and show as read-only. Adding one doesn't move any data. **Test** runs the engine's `Ping`.
_Avoid_: Database URL (the App Store's), credentials

**Move** _(clickhouse)_:
Taking a store from one Storage engine to another without a gap, from the Stores card (**Move to ClickHouse**, and back). New data is written to both engines; each older day is copied with `ExportDay` and `ImportDay` and its count checked; when every day matches, reads switch to the new engine in one step and writing to the old one stops. The card shows days copied out of the total and the time left, and has **Pause** and **Cancel move**. Progress is kept in local state, so a move resumes after a restart; if the new engine is down the move waits while writes go on to the old one. The footer says "Log Store: moving to ClickHouse" (or "Flow Store: ...") meanwhile. For the Flow Store a day is every Table's rows of that UTC day, and the Sets are one more day; Domain Rollups and Top Remote IPs are not built while it moves, and are caught up after the switch (ADR 0010, #235). Every move and every deletion of an old copy is in the audit log.
_Avoid_: Migration (that is for schema changes), copy, sync

**Old copy** _(clickhouse)_:
A store's data on the engine it moved away from. It stays, no longer written to, until someone presses **Delete the old copy**; nothing else deletes it. Moving back to that engine reuses it: every day is copied again over it. A Connection that holds an old copy can't be removed.

**Log Store** _(logs)_:
Where Log Lines are kept: a store of its own, separate from the Flow Store, in `/data/logs.duckdb` by default. It has its own retention (days), which one Data Source can differ from, and a disk budget, both of which drop whole days. Senders' lines reach it through one bounded write queue, which refuses lines when full instead of waiting. The footer names its engine, such as "Log Store: DuckDB".
_Avoid_: Log database, log table

**Arrival id** _(code term)_:
The number a Log Store engine gives each Log Line as it is written, rising in arrival order. Search breaks ties on it, and Tail's Cursor is one. A late line with an old time still gets a new id, so Tail never skips it. The ClickHouse engine keeps its counter in the process and enforces one Flowmon per database with a claim row (ADR 0010).

**Log Line** _(logs)_:
One line of a log from a server, an app or Flowmon itself: when it happened, which Data Source it arrived through, the host, app, unit and container that wrote it, a severity on the syslog scale (0 emergency to 7 debug), the message, its other fields, and a trace and span ID when the sender gave them.
_Avoid_: Log entry, log record, event (an Event is a notification occurrence)

**Session** _(logs)_:
Every Log Line that shares one span ID, in time order, such as one Stalwart SMTP connection. Fetched by span ID, with `GET /api/logs/session/{spanId}`.
_Avoid_: Trace (a trace ID can cover several sessions), connection

**Facets** _(logs)_:
The hosts, apps, units, containers and Data Sources seen in a time range, each with how many Log Lines it has, for the Logs page's filter menus. Each list ignores the filter on its own field, so a menu still offers the other values.

**Live tail** _(logs)_:
The Logs page's switch that follows new Log Lines as they arrive, from `GET /api/logs/tail`. It is off, live, or paused: scrolling away from the top pauses it, and a "N new lines" pill resumes it. It ignores the time range.
_Avoid_: Streaming, follow mode

**Log group** _(logs)_:
The Logs page's grouping of Log Lines by unit, container or app, each group with its line count (from Facets). Opening a group lists its lines.

**OTLP logs** _(logs)_:
A Data Source kind that receives logs over OTLP/HTTP at `/otlp/v1/logs`, from Stalwart or any app with an OpenTelemetry exporter. Its key is made by Flowmon, sealed with `secret.key`, shown in full once and replaced by rotating it. Its health is the time of the last line received and the lines in the last minute.
_Avoid_: OpenTelemetry source, collector

**Quiet after** _(logs)_:
The setting every log Data Source has for how long it may receive no line before it turns unhealthy, 30 minutes unless changed, or "never" for a sender that is quiet by nature. A timer in the Data Source framework checks every second, so the Source reads "No lines for 42 minutes" while the sender is silent, and recovers on the next line. The "Data Source failing" Rule reports it like any other failure. A Source that never received a line counts from when it started.
_Avoid_: Silence alert, heartbeat

**Sender time** _(logs)_:
The field `sender_time` on a Log Line whose own time was older than the log retention or more than a day ahead. The line is filed at the time Flowmon received it, and this field keeps what the sender said.

**Diagnostics** _(logs)_:
The Settings page, for Admins only (`system:logs`), that shows what Flowmon itself logs; it was called System logs. It has the Logs page's table, filters and Live tail, with a Component filter, and rows for the Log level and how long Flowmon's logs are kept. The Logs page hides Flowmon's own Log Lines by default; an Admin can show them there with a switch, and nobody without `system:logs` ever sees them.
_Avoid_: System logs, application logs, server log

**Flowmon source** _(logs)_:
The built-in source, with the ID `flowmon`, of Flowmon's own Log Lines in the Log Store. It is not a configurable Data Source and no Data Source list shows it. It is kept 7 days by default, set in Settings, Diagnostics and not with the other Log retention.

**Component** _(logs)_:
Which part of Flowmon wrote a record, such as `collector`, `ingest`, `rollup`, `retention`, `datasource.adguard`, `datasource.snmp`, `datasource.syslog`, `notify`, `auth`, `http` or `logs`. It is the `component` attribute of the logger each subsystem is given, and it is the App of the Log Line.

**Ring buffer** _(logs)_:
The last 20,000 records Flowmon logged, held in memory. Settings, Diagnostics reads it first, so the page works when the Log Store is broken, and continues from the Log Store for anything older. A restart empties it; the Flowmon source keeps the history.

**Log level** _(logs)_:
The level Flowmon logs at: Debug, Info, Warn or Error. It starts at `FLOWMON_LOG_LEVEL` and an Admin can change it in Settings, Diagnostics for 15 minutes, 1 hour or until restart; it then goes back to the level it started with. The change applies to stdout too and is written to the audit log, the return as well.

**Journal** _(logs)_:
A Data Source kind that receives a systemd journal from `systemd-journal-upload` at `/journal/<key>/upload`, for Podman servers with quadlets and containers and for any systemd host. The key is the last part of the address, because the uploader can't send a header. Flowmon drops entries it has stored already by their `__CURSOR`, so a resent batch stores nothing twice. Its health is the same as OTLP logs: the time of the last line received and the lines in the last minute.

**Log origin** _(logs)_:
Where a Log Line came from, for matching it to a Device: its sender address, or its host name. A line belongs to the Device that held its sender address at its time, found the way Flows are matched (the addresses each Device used, and when, kept in the Flow Store). A sender no Device held falls back to the Device whose name is the line's host, unless two Devices share the name. A trusted proxy's address names no Device. Flowmon's own lines have none.
_Avoid_: Log device, source (that is the Data Source)

**IP field** _(logs)_:
A field of a Log Line known to hold an IP address, such as Stalwart's `remoteIp`. The list is `logstore.IPFields`. The Logs page shows the address in each as a link with a menu: its Local Host or Remote IP page, the Flow Explorer around the line's time, and the lines that mention it. A line's sender address gets the same menu.

**Mention** _(logs)_:
A Log Line mentions an IP address when the address is its sender, the value of an IP field, or a whole address in its message. "Lines mentioning this IP" is the Logs page filtered that way, and the Remote IP page counts them.

**Syslog** _(logs)_:
A Data Source kind that receives syslog on UDP, TCP (octet counting or newline framing) and TLS ports of its own, from routers, NAS boxes and anything else that only speaks syslog. It reads RFC 5424 and RFC 3164 and the variants of MikroTik, UniFi, OpenWrt, pfSense and OPNsense, Synology and Docker's `syslog` log driver; a line it can't read is stored whole as its message. It has no key: who may send is its Sender allowlist. Its health is the same as OTLP logs, and its warnings carry the counts of what it dropped.
_Avoid_: Syslog server, rsyslog, remote logging

**Sender allowlist** _(logs)_:
The addresses and networks a Syslog Data Source accepts lines from. A datagram or connection from any other address is counted and dropped, and never stored. Each Log Line records the address it came from (its sender). A UDP sender's address can be forged, so the list is a filter and not a login.
_Avoid_: Whitelist, ACL

**Sender rate limit** _(logs)_:
How many Log Lines a second a Syslog Data Source takes from one sender address. UDP lines over it are counted as dropped; TCP and TLS are read more slowly, so the sender's own buffer holds the rest and nothing is lost.
_Avoid_: Throttle, quota

**Log Rule** _(logs)_:
A Rule made from the "Log lines match" Rule Template, or one of its two built-in Rules ("A sender's lines contain errors" and "Repeated sign-in failures"). It counts the Log Lines a filter matches in a window, once a minute, and notifies when there are more than a number: "When more than 10 log lines (field event=auth.failed) arrive in 5 minutes, per remoteIp." Its filter is the one `/api/logs` takes. It never matches Flowmon's own logs. Only users who can read logs see it, its Events and its mutes, and a user Recipient who can't read logs gets none of its messages; a Channel named directly gets the lines and so does everyone who reads that Channel.
_Avoid_: Log alert, log monitor

**Per** _(logs)_:
The part of a Log Rule that counts each value on its own: nothing, Data Source, host, unit, app, container or a field such as `remoteIp`. The value is the Event's subject (`logs:<value>`), so cooldowns and mutes work per value. A Data Source value is written by its name in messages.

