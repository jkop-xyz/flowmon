import type { ChannelLatestDelivery, EventDigest, EventRun, NotificationEvent, NotificationEventWire } from "@/lib/api"
import { groupEvents, runOf } from "@/lib/event-groups"

/**
 * The digest the server gives of these Events (newest first, as the log lists them), for tests
 * that describe the day as Events: their runs, and each Channel's newest sent or failed delivery.
 */
export function digestOf(events: (NotificationEvent | NotificationEventWire)[]): EventDigest {
  const runs = groupEvents(events).map((g): EventRun => {
    const [latest] = g.events
    const { rule, kind, kindLabel, title, count, addresses } = runOf(g)
    return {
      rule,
      ruleName: latest.ruleName,
      kind,
      kindLabel,
      subject: latest.subject,
      title,
      count,
      newest: latest.time,
      addresses,
      problem: g.problem,
    }
  })
  const channels = new Map<string, ChannelLatestDelivery>()
  for (const e of events)
    for (const d of e.deliveries ?? [])
      if ((d.state === "failed" || d.state === "sent") && !channels.has(d.channel))
        channels.set(d.channel, {
          channel: d.channel,
          failed: d.state === "failed",
          at: e.time,
          error: ("error" in d && d.error) || undefined,
          diagnosis: d.diagnosis,
        })
  return { events: events.length, runs, channels: [...channels.values()] }
}
