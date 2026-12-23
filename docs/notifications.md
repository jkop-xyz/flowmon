# Notifications

Reference for Notification Channels. Set them up under Notifications → Channels; each has a **Send test** button.

A Channel's settings are stored in the Flow Store, and its secrets are sealed with `secret.key` in the data directory. If that key changes, its Channels turn off until you enter their secrets again. The API never returns a secret, only which ones are set.

A stored secret goes only where it was entered for. If you change where a Channel connects (its URL, server, SMTP host, port, security or certificate check), enter its secrets again or remove them, both to save and to send a test.

The Channels tab and `GET /api/notifications/channels` show a Channel's settings and last test only to users who can change Rules or Channels (`rules:write` or `channels:write`). Anyone else sees only each Channel's name, kind and whether it is on. In the same way, Activity (`GET /api/notifications/events`) and the Reports list (`GET /api/notifications/reports`) show each delivery's state to everyone, but the far end's answer (`error`) only to those users.

Every request has the header `User-Agent: flowmon/<version>` and a 10 second timeout. A failing far end shows in Flowmon as its status and the start of its answer, such as `ntfy: 401 Unauthorized: {"code":40101,"http":401,"error":"unauthorized"}`. A personal Channel's error gives only the far end's status, such as `ntfy: 401 Unauthorized`, or says that the message couldn't be delivered when nothing answered (see [Users as Recipients](#users-as-recipients)).

Enter the address that takes the messages itself, not one that redirects to it. A redirect with `301`, `302` or `303`, such as a proxy's from `http` to `https`, makes the sender drop the message, so Flowmon doesn't follow it and the send fails with what to change. A shared Channel follows `307` and `308`, which keep the message.

## Links and the Public URL

A message links to the Flowmon page it is about, built from the Public URL (Settings → Public URL, or `FLOWMON_PUBLIC_URL`, which locks it). It is an absolute `http` or `https` address without a query, such as `https://flowmon.example.net`. Empty, messages are sent without links.

## ntfy

| Setting | Meaning |
|---|---|
| Server | Your ntfy server, default `https://ntfy.sh` |
| Topic | Secret, because anyone who knows a topic on a public server can read it. 1 to 64 letters, digits, `-` or `_`. Through the API it goes in `secrets`. A `topic` sent in `settings` and not in `secrets` is still taken as the secret, as entered; this form is deprecated and will be removed in a later release |
| Access token | Secret. Sent as `Authorization: Bearer <token>` |
| Username, Password | Secret password. Sent as HTTP Basic. Use a token or a login, not both |

Flowmon publishes as JSON with `POST <server>`. The priority maps to ntfy's: low 2, normal 3, high 4, urgent 5. The link is the notification's `click` action, the tags are ntfy tags, and the body is formatted as Markdown.

## Email

| Setting | Meaning |
|---|---|
| SMTP server, Port | Where to send. Usually 587 with STARTTLS, 465 with TLS, 25 with None |
| Security | STARTTLS, TLS, or None. None sends everything in the clear and is accepted only for a server on a private, loopback or link-local address |
| Username, Password | Secret password. Both or neither. PLAIN, or LOGIN for a server that only offers it |
| From address, From name | The sender |
| To | One or more addresses, one per line or separated by commas |
| Server certificate | Checked by default. "Skip the certificate check" accepts any certificate, for a server on your own network with a self-signed one |

Each message is `multipart/alternative`: the Markdown as plain text, and a small HTML card with inline styles and no remote images. It carries `Message-ID` and `Date`. Messages about the same Rule and subject carry the same `In-Reply-To` and `References`, so mail apps keep them in one conversation. A refusal shows as the server said it, such as `email: 535 5.7.8 Authentication failed`.

## Discord

| Setting | Meaning |
|---|---|
| Webhook URL | Secret, because it holds a token. Channel settings, Integrations, Webhooks |

Flowmon sends one embed: the title (cut at 256 characters), the body as the description (cut at 4096), a colour by priority, the link as the embed's address, and the footer "Flowmon". Messages never ping `@everyone` or roles. When Discord answers 429 with a wait, Flowmon waits that long (at most 30 seconds) and tries once more.

## Telegram

| Setting | Meaning |
|---|---|
| Bot token | Secret. From @BotFather |
| Chat ID | Your own, a group's, or `@channelname`. Send your bot a message and read `chat.id` from `https://api.telegram.org/bot<token>/getUpdates` |

Flowmon sends with `parse_mode: HTML` and converts the Markdown to Telegram's HTML subset, escaping everything else. The link is an "Open in Flowmon" button. Telegram refuses a message with a button to an address whose host has no dot, such as `http://flowmon:8080` or `http://localhost:8080`, so with such a Public URL the message ends with the address as text instead. A low priority message is sent silently. A 429 is retried once after the wait Telegram gives, at most 30 seconds.

## Gotify

| Setting | Meaning |
|---|---|
| Server | Your Gotify server |
| App token | Secret. Sent as `X-Gotify-Key` |

The priority maps to Gotify's: low 2, normal 5, high 8, urgent 10. The body is displayed as Markdown (`client::display`) and the link opens when the notification is tapped (`client::notification`).

## Webhook

| Setting | Meaning |
|---|---|
| URL | Where to `POST`. `http` or `https` |
| Extra headers | Secret. One `Name: value` per line, such as `Authorization: Bearer abc` |
| Signing secret | Secret. Signs each request, see below |

Any `2xx` answer counts as delivered. Anything else is an error, and the message is not retried by a test.

### Body

`Content-Type: application/json`, UTF-8:

```json
{
  "version": 1,
  "title": "Test from Flowmon",
  "body": "If you can read this, this channel works.",
  "priority": "normal",
  "link": "https://flowmon.example.net/notifications",
  "tags": [],
  "event": null
}
```

| Field | Type | Meaning |
|---|---|---|
| `version` | number | The body's version, `1`. It changes only for a breaking change |
| `title` | string | The message's title |
| `body` | string | The message, in Markdown. Characters in a name or a log value that Markdown would read are escaped with a backslash; `event.data` has them as they are, cut to 200 characters like the message; `event.subject` is never cut |
| `priority` | string | `low`, `normal`, `high` or `urgent` |
| `link` | string | Absolute URL of the Flowmon page the message is about; `""` without a Public URL |
| `tags` | array of strings | Short labels, `[]` for none |
| `event` | object or `null` | The Event behind the message, as structured data; `null` for a test. See [Events](#events) |

New fields may be added within version 1, so ignore ones you don't know.

### Signature

With a signing secret, each request carries

```
X-Flowmon-Signature: sha256=<hex>
```

where `<hex>` is the lowercase hex HMAC-SHA256 of the raw request body, keyed with the signing secret. Compute it over the bytes you received, before parsing the JSON, and compare in constant time. For example, in Python:

```python
import hashlib, hmac

def valid(secret: bytes, body: bytes, header: str) -> bool:
    expected = "sha256=" + hmac.new(secret, body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, header)
```

## Rules and Events

Rules say what to watch and whom to tell. Ten are built in: the seven in this table, Line busy, and the two log Rules under [Your own Rules](#your-own-rules). The first four in the table start on, sending to every Channel that exists when Flowmon first starts. If there is none yet, as after an upgrade, they send to the first Channel you add, unless you changed the Rule before that. Other Channels you add later are not added to them: open Notifications → Rules and pick them, or use **All Channels**. You can switch a Rule off, change its Recipients and its cooldown, but not delete it.

| Rule | Tells you when |
|---|---|
| New Device | A Device is seen for the first time. The Devices known when Flowmon first looked don't count, a Private Address merged into a known Device doesn't count, and a Private Address waits 11 minutes for that merge |
| Flows stopped or resumed | Approved Exporters sent no Flows for `FLOWMON_NO_FLOWS_WARNING` (the banner's condition), and when one arrives again |
| Data Source failing or recovered | A Data Source has been failing for 2 minutes, and when it is healthy again |
| DNS that bypasses AdGuard Home | A Device sends DNS (port 53, or 853) to a server that isn't an AdGuard Home Data Source or an Exporter. A Local Host whose MAC isn't known is reported by its address. Needs an AdGuard Home source. See [DNS that bypasses AdGuard Home](#dns-that-bypasses-adguard-home) |
| New ASN Owner or country | A Device talks to an ASN Owner or a country it never has. Several from one Device within 10 minutes go out as one message. Off until you switch it on |
| New Registrable Domain | A Device uses a Registrable Domain it never has. Off until you switch it on; phones and laptops make it noisy |
| New inbound Service Port | An internet host connects to a Device on a Service Port it never received on before: the Flow's Service Port is the Device's own port. Outbound browsing doesn't count, and neither do ports from 32768 up, where operating systems pick ports for their own outgoing connections (calls and peer-to-peer traffic use those at both ends). This is read from raw Flows, so its first-run backfill covers only what raw retention holds (7 days by default). Off until you switch it on |

Messages name a Device by its label, else its vendor and MAC, and link to its page through the Public URL.

"Flows stopped or resumed" and "Data Source failing or recovered" tell you what is wrong at the moment you switch them on, also when it began while they were off. A problem they reported before you switched them off isn't reported again.

### DNS that bypasses AdGuard Home

One Event tells when a Device starts to send DNS elsewhere, and names every server it uses then. While that goes on:

- A server the Device hadn't used in the last day gives an Event at the next check, within a minute, and a message unless the Rule's cooldown holds it back. Servers that are new at the same check share one Event.
- Every later day has one Event that names the servers used since the last one. It is recorded in Activity as "reported before and still going on", and no Channel gets it. Days are the server's (`TZ`).
- Once the Device has sent no DNS elsewhere for a day, the bypass is over, and the next one is reported as new.

A Local Host without a known MAC counts by its address. Many hosts change their IPv6 address daily, and without a MAC each new address looks like another host. So each address has its Events in Activity, but a Channel gets at most one message in 24 hours for all such hosts of one IPv6 network (a /64). The others are marked "its IPv6 network had a message in the last 24 hours". A host that goes on and had no message yet gets its turn with a later day's Event, one host a day, so look in Activity for all of them.

Activity shows one row for each Device. Switching the Rule on reports the bypasses that go on at that moment.

What the Rule can't tell:

- DNS over HTTPS uses port 443 and looks like any other web traffic, so it isn't reported.
- A server isn't reported while Flowmon may not know all of AdGuard Home's addresses (see [DNS from AdGuard Home](deploy.md#dns-from-adguard-home)). When that is because a source's hostname was never found, the Rule names the source, and so does Activity while it is empty.
- DNS that AdGuard Home's own address or an Exporter's sends on is not a bypass, so it isn't reported, and the Device page doesn't warn of it.
- A host that asks more than 100 servers within a day, such as one that resolves names itself, gets no Event for each further one. The next Event says that there were more.

### First-time detection

Flowmon records, per Device, when it first talked to each ASN Owner and country, used each Registrable Domain and received on each Service Port. The Device page shows them under **First seen**, whether or not a Rule sends them.

The three first-time Rules start off. Flowmon keeps recording while they are off, so switching one on later tells you only about what is new from then on, not about history.

- Only Rollups behind the Watermark are read, so a Flow that arrives late can't make something look new. Domains are read once Domain Rollups have counted them.
- On first start Flowmon reads the hour Rollups (up to 730 days) without sending anything, so an existing install doesn't announce its history.
- A Device first seen in the last 24 hours is new: what it does is recorded, not sent. The New Device Rule tells you about it.
- **Learning period** (Notifications → Rules, default 7 days): for that long after the first Flows a Flowmon holds, first-time Events are recorded but not sent. An install with more history than that is past it. Activity shows them as "still learning what is normal".
- A Device's new things found in one check go out as one message, and the Rule's cooldown applies as for any Rule.

### Noise control

- **Cooldown**: after a Rule sent a message about a subject (a Device, a Data Source), repeats within its cooldown, one hour by default, are recorded but not sent. A "resumed" or "recovered" message is always sent, and an alert after it counts as new.
- **Batching**: for DNS bypass, a message waits 10 minutes, and Events about one Device in that time go out in it.
- **Mute** a Device for an hour, a day, a week or until you unmute it, from its Activity row or its page. A Local Host without a known MAC is muted by its address, from the Activity row of its DNS bypass, and its page lifts the mute. An address it takes later is not muted. Muted Events are recorded and marked as suppressed.

The Activity page lists every Event with what happened for each Channel: sent, pending (with when it tries again), failed with the Channel's answer, or suppressed with the reason. A failed send is tried again after 1, 5 and 30 minutes, then marked failed. If Flowmon stops while messages are pending, it sends them after it starts. A crash in the moment between a Channel accepting a message and Flowmon recording it can send that message twice.

### Events

A webhook's `event` is an object:

| Field | Meaning |
|---|---|
| `id` | The Event's id |
| `rule` | The Rule's id: `new_device`, `flows_stopped`, `source_unhealthy`, `dns_bypass`, `new_destination`, `new_domain` or `new_inbound_port` |
| `kind` | What happened: `new_device`, `stopped`, `resumed`, `unhealthy`, `recovered`, `bypass`, `new_destination`, `new_domain` or `new_inbound_port` |
| `subject` | What it is about: a Device's MAC, a Local Host's address, a Data Source's id, or `collection` |
| `time` | When, RFC 3339 |
| `data` | The Event's own fields, such as `{"Device":{"MAC":"…","Name":"…","Vendor":"…"},"Address":"…","Seen":"…"}` for a new Device |
| `batch` | Only when the message carries several Events: all of them, each shaped like this one |

A `bypass` Event's `data` has `Server`, the busiest server, and `Servers`, all the servers the Event is about. `More` is `true` when there were more than that. `Protocol` is `DNS` or `DNS over TLS`, `Flows` counts the Flows of the last 15 minutes, and `Since` is when the bypass began. For a Local Host without a known MAC, `Host` is its address, `Device.Name` is the same address and `Device.MAC` is empty. The Event's `subject` is then the address too.

## Message Templates

Each Rule can say something other than the built-in message: shorter pushes, more detail, another language. Notifications → Rules → **Message** on a Rule opens its editor, one tab per kind of message (a Rule that reports a problem and its recovery has two). The title and the body are Go [`text/template`](https://pkg.go.dev/text/template) templates, filled in from the Event's data. The editor lists the placeholders with an example each, such as `{{.Device.Label}}`, and shows a live preview, from the Rule's latest Event of that kind or, without one, from example data. The body is Markdown; each Channel turns it into what it needs.

An empty part keeps the built-in text. **Reset to default** removes the Rule's own message for that kind.

| Function | Does |
|---|---|
| `bytes` | A number of bytes as `1.5 GB` |
| `rate` | Bytes per second as `8 Mbit/s` |
| `duration` | Seconds, or a duration, as `12 minutes` |
| `time` | A time, an RFC 3339 string or Unix seconds, in the server's time zone. An optional Go layout of at most 64 characters follows, `{{time .X "15:04"}}` |
| `link` | The address of a Flowmon path, `{{link "/sources"}}`; empty without a Public URL |
| `md` | Text for the body, with the characters Markdown would read escaped, `{{md .Device.Label}}` |

**Text from elsewhere.** A device names itself, and a log sender chooses its host name and field values. Placeholders hold such text as it is, so in the body a name with `*` or `[text](address)` in it would show as bold text or a link. The built-in messages write it with `md`, and so should yours: `{{md .Headline}}`. A template saved without `md` keeps working as before, and still shows such text as Markdown. The title is plain text and needs no `md`. An address in a name is still shown in full, and most apps make any address they show clickable.

Besides these only the template language's own functions (`if`, `range`, `eq`, `len`, `index`, `print`, `printf` and so on) work. A template can't define or call other templates, `call` is off, `printf` refuses widths above 99, `range` works only over a list placeholder such as `.Lines`, never over a number, and a `range` can't be inside another `range`. What the functions make, written or not, is limited to four times the message's length limit.

- **A bad template is refused on save**, with the problem and its line, such as `the body: body:2: unclosed action`. Flowmon checks it by filling it in with the kind's example data, so a field that doesn't exist is caught.
- **A message is never lost to a template.** If the Rule's template fails when the Event happens, for instance because it writes nothing, Flowmon sends the built-in message and Activity shows a note under it.
- **Templates are limited.** A title is at most 500 characters and a body 4000, a template may write at most 1000 and 8000 bytes, its `range` actions may go through 500 list items in all, and it is cut off after 250 ms. At most two users' templates run at once; one that can't start within 250 ms fails. Built-in messages never wait for users' templates, and one that would be over the write limit is cut instead of failing. The strings that `print`, `printf`, `println`, `html`, `js` and `urlquery` make in one title or body may add up to four times its write limit, written or not; past that the template fails with "the message is too long".
- The webhook's `event.data` is unchanged: it never depends on the template.

## Your own Rules

Notifications → Rules → **New Rule** makes a Rule from a Rule Template. Each template is a sentence you fill in. A Rule made this way can be edited and deleted (its earlier Events stay in Activity as "Deleted rule"). Each Rule shows when it last fired.

| Template | Sentence |
|---|---|
| Traffic over a limit | When *any Device, a Device, a Local Host or the whole network* downloads, uploads or transfers more than *amount* (MB, GB, TB) in *window* |
| Traffic with a country or ASN | The same, counting only traffic with a country (`CN`) or ASN (`15169`) |
| Sustained rate | When the subject downloads, uploads or transfers faster than *rate* (kbit/s, Mbit/s, Gbit/s) for *minutes*: every minute of them must be above it |

- Only traffic with the Internet counts, not traffic between Local Hosts. Amounts are decimal (1 GB is 10^9 bytes). A window or "for" is 1 minute to 24 hours.
- "Any Device" checks every Device on its own, so one Rule can send one message per Device. Devices merged into one count as one.
- Rules are evaluated once a minute, on the minute Rollups that the Watermark has passed. All Rules share one Rollup query per kind of subject.
- **Quiet until it drops.** After a Rule fires, it stays quiet until the value is back under the limit and its cooldown, counted from the message, is over: whichever is later. A crossing inside the cooldown is recorded in Activity as suppressed with the reason `cooldown`. If the value is still over the limit when the cooldown ends, one Event is recorded as suppressed with the reason "still above the limit", and nothing is sent until it drops under.
- **Preview** runs the Rule, as written in the form, over the last 7 days of minute Rollups and says how often it would have sent a message, and how often the cooldown would have held one back.
- Events are about the Device's MAC (or the address, or `network`), so muting a Device mutes its Rules.
- The Rule's `rule` in a webhook `event` is its id, and `kind` is `over`; `data` has `Subject`, `Device`, `Host`, `Headline`, `Rule`, `Measured` and `Limit`.

### The WAN

Two things read the WAN from SNMP Interface Counters instead of Flows, the same way the Overview's WAN load chart does (the WAN Interfaces of your SNMP Data Sources, against the line speed set in Settings, else the Interfaces' speed):

- **Sustained rate** has "The WAN" as a subject.
- **Line busy** is a built-in Rule, off by default: "When the WAN load is above *N* % of line speed for *M* minutes". The load is the busier of download and upload against its line speed; every minute of the *M* must be above *N* %. Edit *N* and *M* on its card.

Without a WAN Interface, or without a line speed for Line busy, the Rule's card says so and the Rule records nothing.

Not covered by these templates: a silent Exporter or Data Source. The built-in "Flows stopped" and "Data Source failing" Rules cover it.

### Log lines

**Log lines match** counts Log Lines. Only users who can read logs (Admins and Operators) see it and its Events in Flowmon: the Rule's filter, its Events, its mutes and the lines in its messages are theirs alone. A user named as a Recipient who can't read logs gets nothing from a log Rule, and the Activity page says why. Their Reports leave log Rules' Events out of the Notifications section. A Channel named directly is different: it gets the log lines, and so does everyone who reads it, so name only Channels whose readers may see your logs. The Rule form says so.

"When *filter* matches more than *N* lines in *window*, per *nothing, Data Source, host, unit, app, container or a field such as `remoteIp`*." The filter is the one the Logs page and `GET /api/logs` take, chosen with the same controls: message text or regex, minimum severity, Data Source, host, app, unit, container and fields. The window is 1 minute to 24 hours. The filter's fields and the *per* field are at most 20, and a field name can't contain `=`, `&`, `#` or spaces.

- It is checked every minute, over the window that ends at that minute. Each value of *per* is counted alone, so cooldowns and quiet-until-it-drops-back work per value, as for the other Rules. A minute that was skipped, such as when the Log Store was slow, isn't counted again for a 1-minute window.
- At most 20 values are reported in one minute. If more are over the limit, one more Event says "and *N* more `remoteIp` values over the limit" and links to the Logs page on that window and filter.
- A message shows the first 200 characters of a value. The Event's subject, a mute and the link keep the whole value, so two long values that start the same are counted and reported apart.
- A message has the count, the value (a Data Source by its name), the first (oldest) matching line of the window, and a link to the Logs page on that window and filter. In a minute with more than 1,500 matching lines the first line is the oldest of the newest 1,500. The link adds only the Rule's own filter and the value, so it opens the lines that were counted.
- Mutes work per subject. An Event's subject is `logs:<value>`, so muting a value mutes it for every log Rule, and a Rule without *per* has `logs:<rule id>`, so muting it mutes that Rule only. These mutes are shown only to users who can read logs.
- **Flowmon's own logs are never matched** by a Log Rule, whatever its filter. An Admin who opens the link sees what the page shows an Admin, which can include Flowmon's own lines if the filter would match them.
- Preview counts the last 7 days the same way the Rule would have. It follows the 1,000 busiest values and stops after 10 seconds.
- Two built-in Rules are off until you switch them on: **A sender's lines contain errors** (error or worse, more than 5 in 5 minutes, per Data Source) and **Repeated sign-in failures** (Stalwart's `auth.failed`, more than 10 in 5 minutes, per `remoteIp`). Stalwart sends `auth.failed` only if you raised its level; see [Logs](logs.md).

A Log Rule reads from the Log Store with one grouped count per Rule per minute; a regex filter is the costliest, so keep its window short.

## Reports

Notifications → Reports → **New Report** makes a summary that arrives on a schedule, for example "every Monday at 08:00, last week's WAN usage, the busiest Devices and everything new".

- **Schedule**: every day, every week on a day, or every month on the 1st, at a time. It runs on the server's clock (`TZ`). A Report covers calendar days before the day it is sent: the day, the 7 days, or the month before. On a day the clocks change that day is 23 or 25 hours long.
- **Sections**, in the order you choose: WAN usage, Busiest Devices, Busiest Remote countries and ASN Owners, Top Registrable Domains (left out when no AdGuard Home Data Source exists), New this period, Notifications sent and Health.
- **Recipients**: any Channels. Email gets the full Report as HTML with a chart (a PNG inside the message); every other Channel gets a short Markdown version with a link to the exact period on the Overview.
- **Send now** sends the last complete period once, to try a Report out. It doesn't change when the schedule sends next. **Preview** in the editor shows the email and chat versions without sending.
- **Wording**: the title and an intro line are Message Templates, filled in from `.Name`, `.Period`, `.From`, `.To` and `.Frequency`, with the same functions and limits as a Rule's message. The default title is `{{.Name}}: {{.Period}}`. A template that fails when the Report is sent is replaced by the built-in wording.

| Section | Where the numbers come from |
|---|---|
| WAN usage | The totals of the Overview's WAN load for the same window, from SNMP Interface Counters; the busiest minute is the minute with the most traffic. Without a WAN Interface it counts Flows with the internet, and says so |
| Busiest Devices, countries, ASN Owners, Domains | The same Rollup queries as the Overview and Devices pages, traffic with the internet, top 10 |
| New this period | New Device and first-time Events recorded in the period, including ones a learning period kept from being sent |
| Notifications sent | Events recorded per Rule. A DNS bypass that was reported before the period and goes on is not counted as a new Event; the section says how many there are |
| Health | Flows stopped and Data Source failing Events, paired with their recoveries, and for how long. A problem that began before the period is in every Report until it ends. One that ends without a recovery, because the Data Source or the last Exporter was switched off or removed or the Rule was off, is only in the Report for the period it began in. Once the log no longer keeps the Event a Data Source's failure began with (90 days), the Report can't name the Data Source. Flows stopped is about all Exporters together, as the Rule is |

- **Restarts and missed Reports**: the end of the last period a Report started is stored, so a Report is never sent twice for a period. If Flowmon was down at the Report's time, it sends the latest period once when it starts, not one per missed period. A newly made or switched-on Report doesn't send periods from before.
- **Watermark**: a Report waits until the Watermark has passed the end of its period, so Rollups are final.
- A failed send is tried again after 1, 5 and 30 minutes; the Report's card shows what happened for each Channel.

## Users as Recipients

A Rule or Report can name users as well as Channels. A user is reached the way they chose on their profile (Profile, Notifications; an admin can edit it from Settings, Users, the bell button):

- **Their own Channels.** Any kind except email (ntfy, webhook, Discord, Telegram, Gotify). Only the owner and admins see them: they are not in the Channels tab, the Activity log shows only "alice via ntfy", and every API route looks Channels up by owner.
- **Their email address**, through the SMTP Channel an admin picks on the Channels tab ("Send users' email through"). The message goes to the user's address, never to the Channel's own addresses. The user has to switch it on; an address alone isn't consent.

A personal Channel reaches only addresses on the internet, because any user can set one up. Flowmon checks the address it connects to, after DNS, and refuses loopback, private, link-local, shared (`100.64.0.0/10`), IETF protocol (`192.0.0.0/24`), benchmarking (`198.18.0.0/15`), reserved, unique local, site-local, Teredo, multicast and unspecified addresses, and an IPv4-compatible, 6to4 or well-known NAT64 (`64:ff9b::/96`) address whose IPv4 address is one of those. It refuses every local-use NAT64 (`64:ff9b:1::/48`) and IPv4-translated (`::ffff:0:0:0/96`) address. It can't tell that a public address is Flowmon's own host or the router's WAN address reached through hairpin NAT, so those aren't refused. It follows no redirect and uses no proxy. When a personal Channel's far end answers with an error, Flowmon shows its status, such as `ntfy: 401 Unauthorized`, but not what it wrote. When nothing answers, it says only that the message couldn't be delivered. For a service on your own network, such as a self-hosted ntfy, an admin adds a shared Channel, which has none of these limits. Personal Channels and the email address can't be added or changed with an API token.

A user who is named but has neither gets nothing. The Rules tab marks them "(no settings)" and says so; the Activity log records "the user has no notification settings". A disabled user gets nothing either, including messages queued before they were disabled. A user can turn one Rule off for themselves (profile, or the "Tell me" switch on the Rule); the others still get it. Reports have no such switch.

The Flow Store keeps a copy of each user's name, email address and disabled flag, refreshed whenever a user changes and every minute, so sending to users keeps working while the App Store is down (ADR 0007). A deleted user's personal Channels are deleted with them.
