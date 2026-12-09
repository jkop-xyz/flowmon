# Log search API

All routes need `logs:read` (Admins and Operators). Lines from Flowmon's own Data Source (`flowmon`, #219) are left out unless the caller also holds `system:logs` (Admins only), in every route below.

Filters, the same on `GET /api/logs`, `/api/logs/facets` and `/api/logs/tail`. A bad value answers 400 with `{"error": ...}`.

| Parameter | Meaning |
|---|---|
| `from`, `to` | RFC 3339 times; `from` is included, `to` is not. |
| `source`, `host`, `app`, `unit`, `container` | Exact value; repeat the parameter to match any of several. |
| `severity` | Minimum severity, by name (`warning`) or number (`4`); more severe lines match too. |
| `q` | Message contains this text, ignoring case. |
| `regex` | Message matches this RE2 expression, case sensitive unless it starts with `(?i)`. Searches at most the newest 24 hours of the range. |
| `field` | `name=value`; repeat for several. The line must have every one. |
| `span`, `trace` | Span or trace ID. |
| `device` | A Device's MAC. Lines from any address it used (merged Devices included), or from a host named like it. Not on `/api/system-logs`. |
| `address` | An IP address. Lines from it, or from the Device that used it. Not on `/api/system-logs`. |
| `mention` | An IP address in its short form. Lines whose sender, one of the fields known to hold an IP (`logstore.IPFields`), or message names it as a whole address (`192.0.2.1` is not in `192.0.2.10`). |

## `GET /api/logs`

Also `limit` (1 to 5000, default 100) and `cursor`. Newest first. The cursor is opaque and stays valid while lines arrive: a line that arrives later never shifts the next page, and none repeats.

```json
{"lines": [{"time": "...", "received": "...", "source": "...", "sender": "...", "host": "...", "app": "...",
            "unit": "...", "container": "...", "severity": 4, "severityName": "warning", "message": "...",
            "fields": {"remoteIp": "192.0.2.7"}, "traceId": "...", "spanId": "..."}],
 "next": "", "scanned": 714285, "cutShort": [], "searched": {"from": "...", "to": "..."}}
```

On `/api/logs` each line also has `device` (`{"mac", "label", "vendor"}`), the Device matched by its sender address, else by its host being the Device's name, and `ips`, the addresses it names: `[{"field": "sender", "address": "192.168.88.20", "local": true}, {"field": "remoteIp", ...}]`. `local` says the address is in the Local Networks. Flowmon's own lines have neither.

`scanned` is how many lines in the time range were searched through. `cutShort` lists the limits that ended the search early, and the answer is still 200 with what was found: `"regexRange"` (the range was cut to the newest 24 hours, `searched` says to what) and `"timeout"` (the query ran out of its 10 seconds; `next` continues from where it stopped).

## `GET /api/logs/facets`

Also `facetLimit` (1 to 1000, default 50). Each list is most frequent first.

```json
{"sources": [{"value": "ds-otlp", "count": 3}], "hosts": [], "apps": [], "units": [], "containers": [], "cutShort": []}
```

## `GET /api/logs/count`

Takes the filters above (`limit` and `cursor` don't apply) and answers how many lines match: `{"count": 12, "cutShort": []}`. The Remote IP page and the Flow detail use it. It counts what the caller may see, so Flowmon's own lines are never in it without `system:logs`.

## `GET /api/logs/session/{spanId}`

Every line of one span, oldest first: `{"spanId": "...", "lines": [...], "cutShort": []}`. `cutShort` may hold `"limit"` (10000 lines) or `"timeout"`.

## `GET /api/logs/tail`

Server-Sent Events of new lines that match the filters. Also `backlog` (0 to 5000, default 100): how many of the newest matching lines to send first. `after` or the `Last-Event-ID` header resumes from a cursor, so a reconnecting `EventSource` misses nothing and repeats nothing.

Each `lines` event carries a JSON array of lines (as above) in arrival order, with the cursor as its `id`. New lines arrive within about 500 ms. A `: keep-alive` comment goes out every 15 seconds. The stream ends when the client disconnects.
