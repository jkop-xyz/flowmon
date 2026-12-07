# Notification Rules, Channels and Events live in the Flow Store

Status: accepted (2026-12-07).

Flowmon reaches out for the first time: it tells you when a Device appears, when Flows stop, when a Data Source fails and when a Device sends DNS around AdGuard Home. Rules (what to watch and whom to tell), Notification Channels (where messages go), the log of Events and the state of every message live in the **Flow Store**, next to Exporter decisions and Data Sources.

## Why the Flow Store

ADR 0001 keeps what collection needs out of the App Store, so collection keeps working when SQLite or Postgres is down. Notifications are the same case, and a stronger one: "Flows stopped" and "Data Source unhealthy" are the messages you most need when something is broken, and a broken App Store is one of the things that breaks. Detecting, recording and sending must not wait for it.

The cost is that Rules, Channels and Events are lost with `flows.duckdb` and aren't shared between instances. The Flow Store backup covers them. Channel secrets are sealed with `secret.key`, as Data Source secrets are.

Names are the exception that proves the rule. A Device's label lives in the App Store. A message names a Device by its label when the App Store answers, and by vendor and MAC when it doesn't, so the message goes out either way.

## Events, Rules and deliveries

A **detector** watches one source and reports each change as an **Event** to one place, `notify.Engine.Emit`. A Rule Template says which kinds of Event it reports and how each reads; a Rule is a template with Recipients, a cooldown and an on/off switch. Adding a Rule Template adds a value to a list, not a change to the pipeline.

Tables: `notification_rules`, `notification_events`, `notification_deliveries` (one row per Event and Channel, with its state and why), `notification_mutes` and `notification_state` (what each detector last saw).

A detector reports **transitions**: Flows going quiet and coming back, a Source failing and recovering, a MAC seen for the first time. It saves what it saw after emitting, and gives each Event an id made from the transition, so a crash between the two records the Event once.

## Sending

One goroutine sends the deliveries that are due. A delivery is marked sent only after the Channel took the message, so a crash between the two sends it again rather than losing it: delivery is at least once, and a duplicate needs a crash in that gap. A failed send waits 1, 5 and 30 minutes and is then marked failed with the Channel's answer. A restart picks up what was pending.

## Noise control

- **Cooldown** per Rule and subject, default one hour. A repeat inside it is recorded and marked suppressed. A recovery is never held back, and an alert after a recovery is a new problem, not a repeat.
- **Batching** for Rules whose Events come in bursts about one subject (DNS that bypasses AdGuard Home): the first Event waits ten minutes, and Events of the same Rule and subject that arrive meanwhile go out in its message. Alerts about one thing, such as Flows stopping, are not held.
- **Mute** a subject (a Device) for an hour, a day, a week or until unmuted. Muted Events are recorded and marked suppressed.

Every suppressed Event stays in the Activity log with its reason, so noise control can be checked rather than trusted.

## Built-in Rules

Created on first start with their defaults, sending to every Channel that exists then. They can be switched off and their Recipients changed, but not deleted. A Channel created later is not added to them: sending to a destination nobody chose for a Rule would be worse than asking once. The Rules tab has an "all Channels" shortcut.

A new Device is announced once, ever. The Devices known when the detector first runs are recorded without a message, and a Private Address waits eleven minutes, so the merge that finds its earlier Device has run (ADR 0005).

## Consequences

- The App Store being down doesn't stop detection or sending. It stops names (labels) only.
- Webhook receivers get an `event` object with the Event's typed data, so they can act on it without parsing the text.
- Learning periods for first-time Events (a new ASN Owner for a Device) and editable Message Templates come with their own tickets and use the same tables.
