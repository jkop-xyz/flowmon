# Search

The search box in the top bar goes straight to a page from an address or a name. Press `⌘K` (`Ctrl+K` elsewhere) or `/`, or click the box. On a phone the box is a magnifier that opens a full-screen search. `/` does nothing while focus is in a text field; `⌘K` and `Ctrl+K` work everywhere.

Arrow keys move, Enter opens the highlighted result, Esc closes. The first result is highlighted, so typing an address and pressing Enter is enough.

## What it understands

| You type | You get |
|---|---|
| An IP in a Local Network | Its Device, or its Local Host if no Device used it, and the Devices and Local Hosts at the addresses that start with it: `192.168.88.5` offers `.50` to `.59` too. A Local Host counts when it had traffic in the last week; an address with nothing at it is offered alone, marked so. Its Remote IP page too, if it was ever seen as a Peer |
| Any other IP | Its Remote IP page, with the ASN Owner and country in the result line |
| A MAC address | Its Device. `aa:bb:cc:dd:ee:ff`, `aa-bb-cc-dd-ee-ff`, `aabb.ccdd.eeff`, `aabbccddeeff`, either case |
| A network such as `192.168.88.0/24` | The Flow Explorer filtered to it. A network outside your Local Networks works for IPv4 only |
| Anything else | Devices (name, the name pages guess from the vendor such as "Google device", vendor, MAC or an address they used), Local Hosts (Host Labels and known reverse DNS names), Exporters, Data Sources, domains and ASN Owners. Domains are the Registrable Domains Local Hosts exchanged traffic with, and, for three characters or more, the names DNS Data Sources logged lookups of in the last week (counted by UTC day, so up to eight days); each opens its Domain page. Each list shows five, domains eight; "Show all" opens the Devices or Local Hosts list filtered by the text |

An address may carry a port (`192.0.2.7:443`, `[2001:db8::1]:443`).

Users who can read logs also get "Search logs for …", which opens the Logs page filtered by the text.

## Recent searches

With nothing typed, the box lists your last searches that opened something. They are kept in this browser only, per user.

## API

`GET /api/search?q=` needs `read` and returns `{query, kind, groups}`: `kind` is what the query was recognised as (`ip`, `mac`, `cidr` or `text`), and each group has a `kind`, a `label`, up to five `results` (eight for `domain`; `title`, `detail`, `path`) and, when cut short, `more`.
