# Log search API

All routes need `logs:read` (Admins and Operators). Lines from Flowmon's own Data Source (`flowmon`, #219) are left out unless the caller also holds `system:logs` (Admins only), in every route below.

Filters, the same on `GET /api/logs`, `/api/logs/facets` and `/api/logs/tail`. A bad value answers 400 with `{"error": ...}`.

| Parameter | Meaning |
|---|---|
| `from`, `to` | RFC 3339 times; `from` is included, `to` is not. |
| `source`, `host`, `app`, `unit`, `container` | Exact value; repeat the parameter to match any of several. |
| `excludeSource` | A Data Source ID whose lines are left out, whatever `source` says; repeat for several. The Logs page sends `excludeSource=flowmon` when **Flowmon's own lines** is off. |
| `severity` | Minimum severity, by name (`warning`) or number (`4`); more severe lines match too. |
| `atMost` | The other end: this severity and less severe lines, by name or number. With `severity` set to the same, only that one. |
| `anywhere` | The message, the host, app, unit, container or sender, or the value of a field contains this text, ignoring case. A trace or span ID counts only when the text is all of it, and the names of fields and Data Sources don't count. The field `__CURSOR` of journal lines is skipped. Reads more than `q`, so it takes longer: on 1 million lines of 14 fields each, about 0.2 seconds instead of 0.02. |
| `q` | Message contains this text, ignoring case. |
| `regex` | Message matches this RE2 expression, case sensitive unless it starts with `(?i)`. Searches at most the newest 24 hours of the range. |
| `field` | `name=value`; repeat for several. The line must have every one. |
| `span`, `trace` | Span or trace ID. |
| `device` | A Device's MAC. Lines from the addresses it (and the Devices merged into it) held during `from`/`to`, or from a host named like it or a merged MAC, when the line's sender is not an address another Device held then. A name two Devices share names neither. At most the newest 500 addresses are used; `cutShort` then has `"deviceAddresses"`. Needs `read` as well as `logs:read`. Not on `/api/system-logs`. |
| `address` | An IP address. Lines from it, or from the Device that held it during `from`/`to`. With `device` too, a line must satisfy both. Needs `read` too. Not on `/api/system-logs`. |
| `mention` | An IP address in its short, lower-case form. Lines whose sender, one of the fields known to hold an IP (`logstore.IPFields`, compared exactly), or message names it as a whole address: `192.0.2.1` is in `192.0.2.1:51234` and `addr:192.0.2.1`, not in `192.0.2.10`. In a message an IPv6 address matches in any case, bare or in brackets; a zero-padded form (`2001:0db8::1`) does not match. |

## `GET /api/logs`

Also `limit` (1 to 5000, default 100) and `cursor`. Newest first. The cursor is opaque and stays valid while lines arrive: a line that arrives later never shifts the next page, and none repeats.

```json
{"lines": [{"time": "...", "received": "...", "source": "...", "sender": "...", "host": "...", "app": "...",
            "unit": "...", "container": "...", "severity": 4, "severityName": "warning", "message": "...",
            "fields": {"remoteIp": "192.0.2.7"}, "traceId": "...", "spanId": "..."}],
 "next": "", "scanned": 714285, "cutShort": [], "searched": {"from": "...", "to": "..."}}
```

On `/api/logs` each line also has `device` (`{"mac", "label", "vendor"}`; only for callers who hold `read`), the Device that held the sender address at the line's time (within 10 minutes of the span Flows saw it there), else, for a sender no Device held, the Device named like its host, and `ips`, the addresses it names: `[{"field": "sender", "address": "192.168.88.20", "local": true}, {"field": "remoteIp", ...}]`. `local` says the address is in the Local Networks. Flowmon's own lines have neither.

`scanned` is how many lines in the time range were searched through. `cutShort` lists the limits that ended the search early, and the answer is still 200 with what was found: `"regexRange"` (the range was cut to the newest 24 hours, `searched` says to what) and `"timeout"` (the query ran out of its 10 seconds; `next` continues from where it stopped).

## `GET /api/logs/facets`

Also `facetLimit` (1 to 1000, default 50). Each list is most frequent first.

```json
{"sources": [{"value": "ds-otlp", "count": 3}], "hosts": [], "apps": [], "units": [], "containers": [], "cutShort": []}
```

## `GET /api/logs/count`

Takes the filters above (`limit` and `cursor` don't apply) and answers how many lines match: `{"count": 12, "cutShort": []}`. The Remote IP page and the Flow detail use it. Only on `/api/logs`. It counts day by day, newest first, with one `count(*)` per day, and does not cap the range; when the time limit hits, `count` is what was counted ("at least") and `cutShort` has `"timeout"`. It counts what the caller may see, so Flowmon's own lines are never in it without `system:logs`.

## `DELETE /api/logs`

Deletes the lines that the filters above match. Needs `sources:write` as well as `logs:read`. Name each Data Source with a `source`; `flowmon` is refused. Without `to`, it deletes up to now. Unlike a search it doesn't cap the range of a `regex`. `GET /api/logs/count` with the same filters and `forDelete=true` counts what it would delete. A `device` with more than 500 addresses is refused with 400.

`{"done": true, "lines": 9059}` says how many lines were deleted. A delete that takes more than 5 seconds answers `{"done": false, "lines": 0, "id": "…"}` and goes on in the background. `GET /api/logs/deletes/{id}` answers the same way, after 5 seconds at most, so ask it until `done` is true. It answers 404 when there is no such delete, or it ended long ago. When 100 deletes wait, the next gets 409.

`DELETE /api/sources/{id}?lines=true` deletes a Data Source and then its lines, and answers the same. Without `lines=true` it answers 204 and the lines stay.

### Behind a reverse proxy

The receivers record the address that connected as a line's sender. When that is a trusted proxy (`FLOWMON_TRUSTED_PROXIES`), it stands for every client behind it, so a line from it is given no Device by address or host name, and the Device filter leaves the proxy's address out. Matching by the forwarded client address is not done: the receivers don't read it.

## `GET /api/logs/histogram`

Takes the filters above (`limit` and `cursor` don't apply) and answers how many lines match per step, by severity, for the chart above the Logs page's list. Only on `/api/logs`.

```json
{"from": "2026-12-21T10:00:00Z", "to": "2026-12-21T11:00:00Z", "step": 60,
 "series": [{"severity": "error", "counts": [0, 2, 0, ...]}, {"severity": "info", "counts": [14, 9, 11, ...]}], "cutShort": []}
```

- `step` is in seconds. It is the shortest of 5, 10, 15 and 30 seconds, 1, 2, 5, 10, 15 and 30 minutes, 1, 2, 3, 6 and 12 hours, and a day that cuts the window into at most 120 steps, counting the extra step an unaligned start adds: a minute for an hour, 15 minutes for a day, a day for 90 days.
- `from` is the window's start rounded down to a step; step `i` starts at `from + i × step`. Every series has a count for every step, 0 when it had no lines.
- `series` holds the severities that have lines in the window, most severe first.
- With no `from` the window is the hour up to `to` (default now). A window longer than 90 days keeps its newest 90.
- Like the count it reads day by day, newest first; when the time limit hits, the older steps are short and `cutShort` has `"timeout"`.

## `GET /api/logs/session/{spanId}`

Every line of one span, oldest first: `{"spanId": "...", "lines": [...], "cutShort": []}`. `cutShort` may hold `"limit"` (10000 lines) or `"timeout"`.

## `GET /api/logs/tail`

Server-Sent Events of new lines that match the filters. Also `backlog` (0 to 5000, default 100): how many of the newest matching lines to send first. When finding them takes longer than 10 seconds, because few lines match in a large store, the stream starts without them. `after` or the `Last-Event-ID` header (which wins) resumes from a cursor, so a reconnecting `EventSource` misses nothing and repeats nothing.

Each `lines` event carries a JSON array of lines (as above) in arrival order, with the cursor as its `id`. New lines arrive within about 500 ms. A `position` event, whose `id` is the cursor and whose data is `{}`, comes at the start when no line does, and every 15 seconds, so a stream on which nothing matched for a long time also resumes from where it was. While the store is empty there is no cursor, and a `: keep-alive` comment goes out instead. The stream ends when the client disconnects.
