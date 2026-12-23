import type { EventRun, NotificationEvent } from "@/lib/api"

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
  /** The distinct addresses the Events name (a DNS bypass names the servers it went to). */
  addresses: string[]
  problem: boolean
}

const eventKey = (e: NotificationEvent) => `${e.rule}\u0000${e.kind}\u0000${e.subject}`

/** The kinds that have one group for each subject, whatever the gaps: a DNS bypass that goes on has an Event a day. */
const oneGroupKinds = new Set(["bypass"])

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
    if (group && oldest && (oneGroupKinds.has(e.kind) || new Date(oldest.time).getTime() - new Date(e.time).getTime() <= windowMs)) {
      group.events.push(e)
    } else {
      const fresh: EventGroup = { key, events: [e], addresses: [], problem: false }
      open.set(key, fresh)
      groups.push(fresh)
    }
  }
  for (const g of groups) {
    g.addresses = [...new Set(g.events.flatMap((e) => e.servers ?? []))]
    g.problem = g.events.some(isProblem)
  }
  return groups
}

/** What a line about repeats reads of a run of Events: from the Events, or from the server's digest. */
export type Run = {
  key: string
  rule: string
  kind: string
  kindLabel: string
  title: string
  /** How many Events tell something new: without the daily ones of a bypass that goes on. */
  count: number
  addresses: number
  /** It has such a daily Event. */
  goesOn?: boolean
}

/** A group of Events as a run. */
export function runOf(g: EventGroup): Run {
  const [latest] = g.events
  const { rule, kind, kindLabel, title } = latest
  const count = g.events.filter((e) => !e.ongoing).length
  return { key: g.key, rule, kind, kindLabel, title, count, addresses: g.addresses.length, goesOn: count < g.events.length }
}

/** A run the server counted. */
export const digestRun = (r: EventRun): Run => ({ ...r, key: `${r.rule}\u0000${r.kind}\u0000${r.subject}` })

/** The kinds whose notice for several Devices reads as one line ("DNS bypasses AdGuard Home: 55× from 4 Devices"). The other kinds name different things, so each run keeps its own line. */
const mergedKinds = new Set(["bypass"])

/**
 * The runs of one Rule, kind and subject added up, since a Device whose Events came in the morning and
 * again in the evening is still one Device. Pass them newest first: the title is the newest one's. Runs
 * may name the same addresses, so how many a sum names isn't known, and it says none.
 */
function addUp(runs: Run[]) {
  const sums = new Map<string, Run>()
  for (const r of runs) {
    const sum = sums.get(r.key)
    sums.set(r.key, sum ? { ...sum, count: sum.count + r.count, addresses: 0 } : r)
  }
  return [...sums.values()]
}

/**
 * The lines to draw for runs, newest first: those of one Rule and a merged kind share a line, with one
 * entry for each Device, and any other Rule, kind and subject has its own. What happened fewer than
 * `atLeast` times in all is left out.
 */
export function byRuleAndKind(runs: Run[], atLeast = 1) {
  const lines = new Map<string, Run[]>()
  for (const r of addUp(runs)) {
    if (r.count < atLeast) continue
    const line = mergedKinds.has(r.kind) ? `${r.rule}\u0000${r.kind}` : r.key
    lines.set(line, [...(lines.get(line) ?? []), r])
  }
  return [...lines.values()]
}

/**
 * The text of one line of `byRuleAndKind`. Several entries (the same notice for several Devices)
 * read as one: "DNS bypasses AdGuard Home: 55× from 4 Devices".
 */
export function repeatedSummary(runs: Run[]) {
  if (runs.length === 1) return runSummary(runs[0])
  const total = runs.reduce((n, r) => n + r.count, 0)
  return `${runs[0].kindLabel}: ${total}× from ${runs.length} Devices`
}

/**
 * A group in a line: "Phone bypassed AdGuard Home 42× to 15 addresses", or the title and the count. One
 * bypass that goes on for days has no count: "Phone still bypasses AdGuard Home to 2 addresses".
 */
export const groupSummary = (g: EventGroup) => runSummary(runOf(g))

function runSummary(r: Run) {
  if (r.kind === "bypass") {
    const to = r.addresses > 0 ? ` to ${r.addresses} ${r.addresses === 1 ? "address" : "addresses"}` : ""
    if (r.goesOn && r.count <= 1) return `${r.title}${to}`
    return `${r.title.replace(/ (still )?bypasses /, " bypassed ")} ${r.count}×${to}`
  }
  return r.count === 1 ? r.title : `${r.title} ${r.count}×`
}
