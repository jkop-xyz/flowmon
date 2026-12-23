# Notification Rules, Channels and Events live in the Flow Store

Status: accepted (2026-12-07).

Flowmon reaches out for the first time: it tells you when a Device appears, when Flows stop, when a Data Source fails and when a Device sends DNS around AdGuard Home. Rules (what to watch and whom to tell), Notification Channels (where messages go), the log of Events and the state of every message live in the **Flow Store**, next to Exporter decisions and Data Sources.

## Why the Flow Store

ADR 0001 keeps what collection needs out of the App Store, so collection keeps working when SQLite or Postgres is down. Notifications are the same case, and a stronger one: "Flows stopped" and "Data Source failing" are the messages you most need when something is broken, and a broken App Store is one of the things that breaks. Detecting, recording and sending must not wait for it.

The cost is that Rules, Channels and Events are lost with `flows.duckdb` and aren't shared between instances. The Flow Store backup covers them. Channel secrets are sealed with `secret.key`, as Data Source secrets are.

Names are the exception that proves the rule. A Device's label lives in the App Store. A message names a Device by its label when the App Store answers, and by vendor and MAC when it doesn't, so the message goes out either way.

## Events, Rules and deliveries

A **detector** watches one source and reports each change as an **Event** to one place, `notify.Engine.Emit`. A Rule Template says which kinds of Event it reports and how each reads; a Rule is a template with Recipients, a cooldown and an on/off switch. Adding a Rule Template adds a value to a list, not a change to the pipeline.

Tables: `notification_rules`, `notification_events`, `notification_deliveries` (one row per Event and Channel, with its state and why), `notification_mutes` and `notification_state` (what each detector last saw).

A detector reports **transitions**: Flows going quiet and coming back, a Source failing and recovering, a MAC seen for the first time. It saves what it saw after emitting, and gives each Event an id made from the transition, so a crash between the two records the Event once. Flows going quiet and a Source failing are saved only while their Rule is on: a problem that begins while it is off is reported when the Rule is switched on, if it is still going on.

## Sending

One goroutine sends the deliveries that are due. A delivery is marked sent only after the Channel took the message, so a crash between the two sends it again rather than losing it: delivery is at least once, and a duplicate needs a crash in that gap. A failed send waits 1, 5 and 30 minutes and is then marked failed with the Channel's answer. A restart picks up what was pending.

## Noise control

- **Cooldown** per Rule and subject, default one hour. A repeat inside it is recorded and marked suppressed. A recovery is never held back, and an alert after a recovery is a new problem, not a repeat.
- **Batching** for Rules whose Events come in bursts about one subject (DNS that bypasses AdGuard Home): the first Event waits ten minutes, and Events of the same Rule and subject that arrive meanwhile go out in its message. Alerts about one thing, such as Flows stopping, are not held.
- **A state that goes on** (DNS that bypasses AdGuard Home) is sent when it begins and recorded once a day while it lasts, marked suppressed. Without the daily Event, Activity would show nothing for a bypass that began before the time range on screen.
- **One message per IPv6 /64 in 24 hours** for bypasses of Local Hosts without a known MAC. Their subject is the address, which privacy extensions change daily, so cooldown and batching never see a repeat. Each address keeps its own Events. Whether the network had a message is read from the log, as the cooldown is, so a muted host doesn't use it up. The daily Event of a host that never had a message isn't held as ongoing, so a second host with a fixed address gets its message on a later day.
- **Mute** a subject (a Device) for an hour, a day, a week or until unmuted. Muted Events are recorded and marked suppressed.

Every suppressed Event stays in the Activity log with its reason, so noise control can be checked rather than trusted.

## Built-in Rules

Created on first start with their defaults, sending to every Channel that exists then. They can be switched off and their Recipients changed, but not deleted. A Channel created later is not added to them: sending to a destination nobody chose for a Rule would be worse than asking once. The Rules tab has an "all Channels" shortcut.

A new Device is announced once, ever. The Devices known when the detector first runs are recorded without a message, and a Private Address waits eleven minutes, so the merge that finds its earlier Device has run (ADR 0005).

## Consequences

- The App Store being down doesn't stop detection or sending. It stops names (labels) only.
- Webhook receivers get an `event` object with the Event's typed data, so they can act on it without parsing the text.
- Editable Message Templates use the same tables: a Rule's own titles and bodies are a JSON column on `notification_rules`, and an Event notes when its message fell back to the built-in one.

## First-time detection

The `first_seen` table, `(mac, dimension, value) -> first_seen, last_seen`, holds what each Device did first: `asn`, `country`, `domain`, `inbound_port`. Rows are kept under the MAC that did it. A Device is that MAC and those merged into it, joined when the table is read, so a merge or a split neither changes rows nor makes old habits news. A detector fills it from minute Rollups only behind the Watermark, backfills once from hour Rollups, and emits Events for what is new to a Device that is more than a day old. A learning period (set on Notifications → Rules, default 7 days from the oldest Rollup) records Events without sending them. Rollups carry no Remote IP, and their Service Port ignores which end it is on (ADR 0004), so `asn`, `country` and `domain` come from Rollups but `inbound_port` comes from raw Flows: a Flow with an internet peer whose Service Port is the Device's own port. Its backfill covers only what raw retention holds (7 days by default).

## Reports

Reports live in the Flow Store too: the table `notification_reports` holds the schedule, sections, Recipients and the user's title and intro (Message Templates, run through the same sandbox as a Rule's). A Report doesn't go through Events: its message differs per Channel (full HTML with a chart for email, short Markdown for the rest), and an Event holds one text.

What a Report remembers is in `notification_state`: `report:<id>:done` is the end of the last period it started, and `report:<id>:run` is that period's sends with their attempts. The scheduler writes `done` and the pending sends in one transaction before sending anything, then retries each send after 1, 5 and 30 minutes. So a period starts at most once: after a restart a Report that was due while Flowmon was down is sent once, for its latest period only, and a period is never started twice, whatever the schedule is changed to. A crash between a Channel taking the message and Flowmon recording it can send that message twice, as for Events. A Report waits until the Watermark has passed the end of its period.
