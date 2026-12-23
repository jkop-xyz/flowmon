# API changes in 2.8

Flowmon 2.8 changes two answers of the HTTP API, adds routes, fields and parameters, and moves some pages. This page lists each change, so a script written for 2.7 keeps working. To call the API, see [API tokens](api-tokens.md).

The examples send a token kept in `$FLOWMON_API_TOKEN`:

```sh
export FLOWMON_API_TOKEN=fmt_...
```

Each new route needs one permission. The token must hold it, and so must its owner's role.

| Permission | Roles that have it |
|---|---|
| `read` | Viewer, Operator and Admin |
| `preferences:write` | Viewer, Operator and Admin |
| `logs:read` | Operator and Admin |
| `exporters:write` | Admin |

## Answers that change

### `/api/flows` keeps Internal Flows between two Local Hosts

In 2.7, the `remote` filter kept only Inbound and Outbound Flows. In 2.8, when the query also has `host` or `device`, `remote` also keeps the Internal Flows between that Local Host or Device and the `remote` address, in either direction.

`remote` takes an address or an IPv4 network such as `192.168.88.0/24`. With a network, an Internal Flow of the Local Host matches when either of its ends is in the network. Without `host` or `device`, `remote` keeps only Inbound and Outbound Flows, as before.

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/flows?host=192.168.88.20&remote=192.168.88.30"
```

Here 192.168.88.30 is another Local Host. 2.7 answered no Flows. 2.8 lists the Flows between the two. The new `GET /api/flows/groups` filters the same way.

### Batch name lookups leave out values they can't read

Two routes look up names for up to 200 values in one request. In 2.7, one value they couldn't read made the whole request answer `400`. In 2.8, the answer leaves that value out and names the rest. More than 200 values still answers `400`.

| Route | Parameter, repeated | A value is left out when it is not |
|---|---|---|
| `GET /api/reverse-dns` | `ip` | An IP address without a zone such as `%eth0` |
| `GET /api/host-names` | `host` | An IP address or a prefix |

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/host-names?host=192.168.88.20&host=printer"
```

```json
{"names": {"192.168.88.20": {"name": "nas.lan", "source": "dns", "status": "resolved"}}}
```

Each key in `names` is a value as you sent it. Check that a key is there before you read it.

## New routes

### `GET /api/flows/groups`

Needs `read`. Sums the Flows that `GET /api/flows` would list and returns the groups with the most bytes first. It takes the filters of `GET /api/flows` (`from`, `to`, `exporter`, `host`, `device`, `remote`, `asn`, `protocol`, `port`, `domain`, `country` and `direction`), and these:

| Parameter | Meaning |
|---|---|
| `by` | Required. `host` (Local Host), `peer`, `service` or `exporter`. Any other value answers `400`. |
| `limit` | The most groups returned. 100 when absent, at most 500. A larger value answers `400`. |

`sort`, `order` and `offset` don't apply.

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/flows/groups?by=peer&host=192.168.88.20"
```

```json
{"groups": [
  {"key": "203.0.113.7", "protocol": 0, "servicePort": 0, "flows": 412, "bytes": 88120334, "packets": 61022},
  {"key": "192.168.88.30", "internal": true, "protocol": 0, "servicePort": 0, "flows": 37, "bytes": 1204410, "packets": 2210}
 ],
 "total": 2, "rawFrom": "2026-12-15T00:00:00Z"}
```

- `key` is the Local Host, Peer or Exporter address. It is empty by `service`, and for Flows without one, such as a Transit Flow by `host` or `peer`.
- `internal` is `true` when the Peer is a Local Host. It is left out when false.
- `protocol` and `servicePort` name the Service by `service`. They are `0` for the other groupings.
- An Internal Flow has a Local Host at each end, so by `host` or `peer` it counts under both ends.
- `total` is how many groups there are. It is larger than the length of `groups` when `limit` cut the list.
- `rawFrom` is the start of the oldest raw Flows kept. `hostMatch` is there when `host` was a Host Name, as on `GET /api/flows`.
- By `peer`, the groups cover at most the last 7 days of the range, because their cost grows with the number of distinct Peers. A longer range is counted from 7 days before `to`. When raw Flows older than that are kept, the answer says where counting started in `cappedFrom`. It is left out when nothing was cut. The other groupings cover the whole range.

### `GET /api/notifications/attention`

Needs `read`. Sums the Events of the last 24 hours, every one of them, for Needs attention and the sidebar badges. It takes no parameters.

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/notifications/attention"
```

```json
{"events": 412,
 "runs": [
  {"rule": "dns_bypass", "ruleName": "DNS bypass", "kind": "bypass", "kindLabel": "DNS bypasses AdGuard Home",
   "subject": "aa:bb:cc:dd:ee:ff", "title": "Phone bypasses AdGuard Home", "count": 250,
   "newest": "2026-12-22T09:58:00Z", "addresses": 3, "problem": false}
 ],
 "channels": [
  {"channel": "14c60fe3c89b4b76", "failed": true, "at": "2026-12-22T09:01:19Z", "error": "HTTP 401",
   "diagnosis": {"code": "credentials_rejected", "raw": "HTTP 401"}}
 ]}
```

- `events` is how many Events the day holds.
- `runs` are the Events of one Rule, kind and subject, each within 6 hours of the one before it, the way Activity groups them. They come newest first. `title` is the newest Event's. `addresses` is how many distinct servers the run's DNS bypass Events name. `problem` is `true` when one of its Events is a problem, as `problems=1` on `GET /api/notifications/events` counts them.
- `channels` holds each Channel's newest delivery that was sent or failed, at the time of its Event. `error` and `diagnosis` are there only for a failed delivery, and only for a user who can change Channels or Rules.
- A token without `logs:read` gets no log Events, as on `GET /api/notifications/events`.

### `GET /api/local-hosts/peers`

Needs `read`. Lists who a Local Host or a Device talked to, per Peer and Service, busiest first. The Talked to table on a Local Host or Device page reads it.

| Parameter | Meaning |
|---|---|
| `host` | An IP address, a prefix, or `device:` and a MAC address, such as `device:aa:bb:cc:dd:ee:ff`. |
| `from`, `to` | RFC 3339 times. The last hour when absent. |
| `exporter` | Only Flows from this Exporter address. |

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/local-hosts/peers?host=192.168.88.20"
```

```json
{"result": {"from": "2026-12-22T09:00:00Z", "to": "2026-12-22T10:00:00Z", "exact": true,
  "items": [{"peer": "203.0.113.7", "kind": "remote", "protocol": 6, "servicePort": 443, "country": "NL",
    "receivedBytes": 80211000, "sentBytes": 7909334, "totalBytes": 88120334, "flows": 412}]},
 "incompleteFrom": "2026-12-22T09:58:00Z"}
```

- `exact` is `true` when raw Flows answered. That needs a range of at most 24 hours that the raw Flows kept still cover. The answer then has at most 500 rows.
- When `exact` is `false`, `reason` is `range` (longer than 24 hours) or `retention` (older than the raw Flows kept). The rows then come from the Top Remote IPs and the Local Peers, at most 200 of each. They have no Service, so `protocol` and `servicePort` are `0`.
- `kind` is `remote` for a Remote IP and `local` for another Local Host. `country` is only on Remote IPs. `addresses` is how many addresses a Host Label's prefix stands for, when a row is one.
- `truncated` is `true` when more rows matched than the answer holds. `estimatedBytes` is the part of `totalBytes` scaled up from sampled Flows.

### `GET /api/logs/histogram`

Needs `logs:read`. Counts the lines that match per step, by severity, for the chart above the Logs page's list. It takes the filters of `GET /api/logs`. `limit` and `cursor` don't apply.

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/logs/histogram?severity=warning"
```

```json
{"from": "2026-12-22T09:00:00Z", "to": "2026-12-22T10:00:00Z", "step": 60,
 "series": [{"severity": "error", "counts": [0, 2, 0]}, {"severity": "warning", "counts": [4, 1, 3]}], "cutShort": []}
```

The window is the hour up to `to` when `from` is absent, and at most 90 days. `step` is in seconds, picked so the window has at most 120 steps. A regex shortens the window to the range it searched. [Log search API](log-search.md#get-apilogshistogram) has the steps and `cutShort`. System logs (`/api/system-logs`) have no histogram.

### `GET` and `PUT /api/me/getting-started`

Whether the token's owner dismissed the Getting started card on the Overview. `GET` needs `read`. `PUT` needs `preferences:write`. Both answer `{"dismissed": true}` or `{"dismissed": false}`, and `false` when the user never set it.

```sh
curl -fsS -X PUT -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  -H "Content-Type: application/json" -d '{"dismissed":true}' \
  "http://flowmon.lan:8080/api/me/getting-started"
```

A body with any other field answers `400`. The setting lives in the App Store. While the App Store is down, both answer `503`.

### `POST /api/exporters/{address}/receive`

Needs `exporters:write`. Takes an ignored Exporter back as approved, with the name, role, subnets and Classification Mode it had when it was ignored. It takes no body.

```sh
curl -fsS -X POST -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/exporters/192.168.88.1/receive"
```

It answers the Exporter as `POST /api/exporters/{address}/approve` does, with `"status": "approved"`. An Exporter that isn't ignored answers `400` with `the Exporter isn't ignored`.

## New fields and parameters

### `diagnosis`

A failure now comes with `diagnosis` next to its error text. It says what went wrong as a code, so a script can act on it without parsing the text.

```json
"diagnosis": {"code": "connection_refused", "params": {"host": "192.168.88.5", "port": "8123"}, "raw": "dial tcp 192.168.88.5:8123: connect: connection refused"}
```

- `code` is one of the codes below.
- `params` holds the facts each code names, all as strings. It is left out when there are none.
- `raw` is the error's own text.

| `code` | `params` |
|---|---|
| `port_in_use` | `port`, `proto` (`udp` or `tcp`). When another Data Source holds the port, also `owner_source_id`, `owner_source_name`, `owner_source_kind` and `owner_source_kind_title`. |
| `connection_refused` | `host`, `port` |
| `timeout` | `host`, when known |
| `credentials_rejected` | None. The far end refused the user name, password, token or key. |
| `dns_failed` | `host` |
| `tls` | `host`, `reason` (`unknown_authority`, `expired`, `hostname_mismatch` or `other`) |
| `unreachable` | `host`, when known |
| `no_lines` | `minutes`. A Data Source that senders push to heard nothing for that long. |
| `secrets_unreadable` | A Data Source's stored passwords can't be decrypted, because `secret.key` changed. Enter them again. `generated` is `true` when it is the key Flowmon made for the sender: rotate it, then turn the source on. |
| `unknown_kind` | `kind`. A stored Data Source of a kind this version of Flowmon doesn't have. |
| `unknown` | None. Read `raw`. |

It appears on these routes:

| Route | Where |
|---|---|
| `GET /api/sources` | Each Data Source's `health.diagnosis`, whenever `health.error` is set. The answers of `POST /api/sources` and `PUT /api/sources/{id}` carry it the same way. |
| `GET /api/snmp-devices/{id}`, `GET /api/exporters/{address}/snmp` | `source.health.diagnosis` |
| `POST /api/sources/test` | Next to `"ok": false` and `message` |
| `POST /api/notifications/channels/test`, `POST /api/notifications/channels/{id}/test` | Next to `"ok": false` and `message` |
| `POST /api/me/notifications/channels/test`, `POST /api/me/notifications/channels/{channel}/test` | Next to `"ok": false` and `message` |
| `GET /api/notifications/channels` | Each Channel's `lastTest.diagnosis`, after a failed test |
| `POST /api/storage/test` | Next to `outcome` and `message`, when a ClickHouse test failed on an error |
| `GET /api/notifications/events` | Each delivery's `deliveries[].diagnosis`, next to `error`. A Data Source failing Event (`unhealthy`) also has `diagnosis` of its own. |
| `GET /api/notifications/attention` | `channels[].diagnosis`, for a failed delivery |
| `GET /api/notifications/reports` | Each `lastRun.items[].diagnosis`, next to `error`, for a message that failed or waits to be tried again |

A failed delivery to a Channel gives only `credentials_rejected` (the far end answered `401` or `403`) or `unknown`.

A diagnosis is kept with the error when it happens, in Flow Store schema 35. A delivery stored before then gets a diagnosis made from its text, which is `unknown`. An Event stored before then has no `diagnosis`. On `GET /api/notifications/events` and `GET /api/notifications/reports`, a delivery's `diagnosis` is cleared together with its `error` for a user who can't change Channels or Rules.

### `failing` and `testedAt` on `GET /api/notifications/channels`

A user who can't change Channels or Rules gets a summary of each Channel. It now has `failing`, `true` when the Channel can't be used or its last test failed, and `testedAt`, the time of its last test. `testedAt` is left out when the Channel was never tested.

### `device` on `GET /api/host-names`

For a `host` that is one address, each name can now carry `device`. It is the Device that held that address most recently, within the last 7 days. Router MACs don't count. A prefix never has `device`.

```json
{"names": {"192.168.88.20": {"name": "nas.lan", "source": "dns", "status": "resolved",
  "device": {"mac": "aa:bb:cc:dd:ee:ff", "label": "NAS"}}}}
```

`label` is the Device's name and `vendor` the maker its MAC belongs to. Each is left out when empty.

### `lastSendFailed` on `GET /api/notifications/rules`

Each Rule now has `lastSendFailed`. It is `true` when a delivery of the Rule's latest message failed, and left out when none did. `lastFired` is still the time of that message.

### `problems=1` on `GET /api/notifications/events`

`problems=1` keeps only the Events that are a problem by themselves. These are Flows stopped (`stopped`), a Data Source failing (`unhealthy`), and any Event a Channel failed to deliver. Any other value is ignored.

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/notifications/events?problems=1"
```

### `kind=change` on `GET /api/audit`

`kind=change` keeps only the entries that changed something. It leaves out signing in and out, the two-factor steps of signing in, and every request that failed. Any other value of `kind` answers `400`. Settings reads its Last change row this way.

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/audit?kind=change&limit=1"
```

### `excludeSource` on the log routes

`GET /api/logs`, `/api/logs/facets`, `/api/logs/tail`, `/api/logs/count` and `/api/logs/histogram` take `excludeSource`. It is a Data Source ID whose lines are left out, whatever `source` says. Repeat it for several, up to 50. A token without `system:logs` always leaves out `flowmon`, Flowmon's own lines, as in 2.7.

```sh
curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/logs?q=error&excludeSource=flowmon"
```

### `indexRoles` on `PUT /api/exporters/{address}/classification`

Needs `exporters:write`, as before. The body can now give Interface Roles by interface number in `indexRoles`, next to `roles`, which gives them by name. A role is `wan`, `lan` or `tunnel`.

```sh
curl -fsS -X PUT -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"classificationMode":"interface","roles":{"ether1":"wan"},"indexRoles":{"7":"lan"}}' \
  "http://flowmon.lan:8080/api/exporters/192.168.88.1/classification"
```

A number's role goes on the interface's current name. While the number has no name, the role stays on the number, and it moves to the name once the Exporter reports one. The body replaces every role, so an interface in neither map loses its role. `GET /api/exporters/{address}/interfaces` now shows the role of an interface that has no name.

## Changes in 2.8.1

Every new route and parameter below works beside the 2.8.0 ones. Nothing was removed.

**New routes**

| Route | Permission | What it does |
|---|---|---|
| `DELETE /api/logs?source=<id>` | `sources:write` and `logs:read` | Deletes the Log Lines of the Data Sources named in `source`, which can be repeated. It takes the filters of `GET /api/logs`, and without a filter or a time range deletes every line. Flowmon's own lines (`flowmon`) can't be deleted here. The answer `{"done": true, "lines": 1200}` has `done: false` when the delete goes on after five seconds. |
| `GET /api/log-store/sizes` | `read` | About how much each Data Source takes: `sources` with `source`, `lines` and `bytes`. The bytes are an estimate. `complete` is `false` while days are still being measured. |
| `GET /api/flow-store/old?olderThanDays=90&kind=raw` | `settings:write` | The days of Flow Data older than that, for each `kind`: `raw`, `minute`, `hour` or `dns`, which can be repeated. `hour` goes only with `minute`, and `minute` only with `raw`. |
| `DELETE /api/flow-store/old` | `settings:write` | Deletes those days. It answers 409 while a Reprocess runs. |

**New parameters**

- `atMost` on the log routes: this severity and less severe lines.
- `lines=true` on `DELETE /api/sources/{id}`: deletes the source's Log Lines too, and answers like `DELETE /api/logs`.
- `logSourceRetentionDays` on `GET` and `PUT /api/settings`: how many days the lines of one Data Source are kept, by its ID. `null` in a PUT makes it follow the common retention again.

**New fields**

- `servers` and `ongoing` on the DNS bypass Events of `GET /api/notifications/events`. A bypass that lasts has one Event a day with `ongoing: true`, which no Channel gets.
- `bypass` on `GET /api/dns-servers`: whether DNS to that server goes past AdGuard Home.
- `sharedAddresses` on `GET /api/dns` and the Remote IP lists: a Device's addresses that other Devices had in the same range.
- `now` on `GET /api/exporters`: the server's clock, which the other times go by.
- The diagnosis code `port_denied`: Flowmon may not listen on that port.

**Answers that change**

- In `runs` of `GET /api/notifications/attention`, all DNS bypass Events about one Device or Local Host are one run, however far apart they are.
- `GET /api/overview/now` has up to 10 Devices and 10 domains. In 2.8.0 it had 5 of each. Traffic without a MAC address now counts for the Device that had the address.
- An admin can no longer reset their own password on the Users route, which answers 409. `POST /api/me/password` changes it.

## Pages and names in the UI

These matter to a script that reads `path` or `label` from the API, and to bookmarks.

- **Search.** The search group of domains is labelled `Domains`, not `Registrable Domains`. Its `kind` is still `domain`. It now holds up to eight results, and includes names DNS Data Sources logged lookups of in the last week. Their lookups are counted by UTC day, so "this week" is seven to eight days. Match on `kind`, not `label`.
- **Search for what pages show.** `GET /api/search` finds a Device without a name by the name pages give it, such as `Google device`. An IP address in a Local Network finds its Device or Local Host, then the Devices and Local Hosts at the addresses that start with it: `192.168.88.5` also finds `.50` to `.59`. A Local Host counts when it had traffic in the last week. An address with nothing at it is offered alone, with the detail `Local Host, no traffic in the last week`.
- **Exporters.** Each Exporter has its own page at `/sources/exporters/<address>`. An IPv6 address keeps its colons. Exporter results from `GET /api/search` now have that `path`, where 2.7 gave `/sources#exporter-<address>`. An old link `/sources#exporter-<address>` opens the Exporter's page. `/sources#classification-history-<address>` opens its classification history on that page.
- **System logs.** System logs are now **Diagnostics**, at `/settings/diagnostics`. `/system-logs` redirects there. The API stays at `/api/system-logs`.

These old pages redirect:

| Old address | New address |
|---|---|
| `/system-logs` | `/settings/diagnostics` |
| `/notifications/activity` | `/activity` |
| `/notifications` | `/notifications/rules` (2.7 opened `/notifications/channels`) |
| `/settings/local-networks`, `/settings/internet-line`, `/settings/public-url`, `/settings/service-names`, `/settings/geoip`, `/settings/retention`, `/settings/sso` | `/settings#` and the old page's name, such as `/settings#retention` |
| `/settings/stores`, `/settings/databases` | `/settings#flow-store` |
| `/settings/learning-period` | `/notifications/rules#learning-period` |
