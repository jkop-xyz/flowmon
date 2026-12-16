import type { NotificationEvent } from "@/lib/api"

/** Events of one Rule, kind and subject that follow each other within this gap are one group. */
export const groupWindowMs = 6 * 60 * 60 * 1000

/** Event kinds that are a problem by themselves: Flows stopped, a Data Source failing. */
const problemKinds = new Set(["stopped", "unhealthy"])

/** A problem is such a kind of Event, or an Event whose message a Channel could not deliver. */
export function isProblem(e: NotificationEvent) {
  return problemKinds.has(e.kind) || e.deliveries.some((d) => d.state === "failed")
}

export type EventGroup = {
  /** Rule, kind and subject: what the Events have in common. */
  key: string
  /** Newest first. */
  events: NotificationEvent[]
  /** The distinct addresses the Events name (a DNS bypass names the server it went to). */
  addresses: string[]
  problem: boolean
}

const eventKey = (e: NotificationEvent) => `${e.rule}\u0000${e.kind}\u0000${e.subject}`

/** The server a DNS bypass Event names, from its message; undefined when the message is worded otherwise. */
function bypassServer(e: NotificationEvent) {
  return e.kind === "bypass" ? /\bto (\S+) instead of\b/.exec(e.body)?.[1] : undefined
}

/**
 * Events grouped by Rule, kind and subject: one run of them, newest first, ends where the gap to
 * the next older one is wider than `windowMs`. Groups come newest first, by their newest Event.
 * Pass the Events newest first, as the API gives them.
 */
export function groupEvents(events: NotificationEvent[], windowMs = groupWindowMs): EventGroup[] {
  const open = new Map<string, EventGroup>()
  const groups: EventGroup[] = []
  for (const e of events) {
    const key = eventKey(e)
    const group = open.get(key)
    const oldest = group?.events[group.events.length - 1]
    if (group && oldest && new Date(oldest.time).getTime() - new Date(e.time).getTime() <= windowMs) {
      group.events.push(e)
    } else {
      const fresh: EventGroup = { key, events: [e], addresses: [], problem: false }
      open.set(key, fresh)
      groups.push(fresh)
    }
  }
  for (const g of groups) {
    g.addresses = [...new Set(g.events.map(bypassServer).filter((a): a is string => !!a))]
    g.problem = g.events.some(isProblem)
  }
  return groups
}

/** The kinds whose notice for several Devices reads as one line ("DNS bypasses AdGuard Home: 55× from 4 Devices"). The other kinds name different things, so each group keeps its own line. */
const mergedKinds = new Set(["bypass"])

/** The groups that belong together in one line: the same Rule and a merged kind, for different Devices. Any other group is a line of its own. */
export function byRuleAndKind(groups: EventGroup[]) {
  const lines = new Map<string, EventGroup[]>()
  for (const g of groups) {
    const { rule, kind } = g.events[0]
    const line = mergedKinds.has(kind) ? `${rule}\u0000${kind}` : g.key
    lines.set(line, [...(lines.get(line) ?? []), g])
  }
  return [...lines.values()]
}

/**
 * One line for groups of one Rule and kind. Several of them (the same notice for several Devices)
 * read as one: "DNS bypasses AdGuard Home: 55× from 4 Devices".
 */
export function repeatedSummary(groups: EventGroup[]) {
  if (groups.length === 1) return groupSummary(groups[0])
  const total = groups.reduce((n, g) => n + g.events.length, 0)
  return `${groups[0].events[0].kindLabel}: ${total}× from ${groups.length} Devices`
}

/** A group in a line: "Phone bypassed AdGuard Home 42× to 15 addresses", or the title and the count. */
export function groupSummary(g: EventGroup) {
  const [latest] = g.events
  const n = g.events.length
  if (latest.kind === "bypass") {
    const title = latest.title.replace(/ bypasses /, " bypassed ")
    const to = g.addresses.length > 0 ? ` to ${g.addresses.length} ${g.addresses.length === 1 ? "address" : "addresses"}` : ""
    return `${title} ${n}×${to}`
  }
  return n === 1 ? latest.title : `${latest.title} ${n}×`
}
