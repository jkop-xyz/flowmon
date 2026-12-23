import { describe, expect, it } from "vitest"

import type { EventRun, NotificationEvent } from "@/lib/api"
import { byRuleAndKind, digestRun, groupEvents, groupSummary, isProblem, repeatedSummary, runOf, type Run } from "@/lib/event-groups"

const base = Date.parse("2026-12-16T12:00:00Z")
const event = (minutesAgo: number, over: Partial<NotificationEvent> = {}): NotificationEvent => ({
  id: `e${minutesAgo}-${Math.random()}`,
  time: new Date(base - minutesAgo * 60_000).toISOString(),
  rule: "dns_bypass",
  ruleName: "DNS that bypasses AdGuard Home",
  kind: "bypass",
  kindLabel: "DNS bypasses AdGuard Home",
  subject: "02:00:00:00:00:01",
  title: "Phone bypasses AdGuard Home",
  body: "Phone sent DNS to 198.51.100.53 instead of AdGuard Home (3 Flows).",
  deliveries: [],
  ...over,
})
const bypassTo = (minutesAgo: number, server: string) =>
  event(minutesAgo, { body: `Phone sent DNS to ${server} instead of AdGuard Home (1 Flow).` })

describe("groupEvents", () => {
  it("counts repeats of one Rule and subject as one group and counts the addresses", () => {
    const events = [bypassTo(1, "198.51.100.1"), bypassTo(2, "198.51.100.2"), bypassTo(3, "198.51.100.1")]
    const [g, ...rest] = groupEvents(events)
    expect(rest).toEqual([])
    expect(g.events).toHaveLength(3)
    expect(g.addresses).toEqual(["198.51.100.1", "198.51.100.2"])
    expect(groupSummary(g)).toBe("Phone bypassed AdGuard Home 3× to 2 addresses")
  })

  it("keeps other subjects and other kinds apart", () => {
    const groups = groupEvents([
      event(1),
      event(2, { subject: "02:00:00:00:00:02" }),
      event(3, { kind: "stopped", rule: "flows_stopped", subject: "collection", title: "Flows stopped" }),
    ])
    expect(groups.map((g) => g.events.length)).toEqual([1, 1, 1])
  })

  it("starts a new group after a gap wider than the window", () => {
    const groups = groupEvents([event(10), event(20), event(20 + 7 * 60)])
    expect(groups.map((g) => g.events.length)).toEqual([2, 1])
  })

  it("orders groups by their newest Event and leaves a single Event's title alone", () => {
    const groups = groupEvents([event(5, { subject: "a" }), event(6), event(7, { subject: "a" })])
    expect(groups.map((g) => g.events.length)).toEqual([2, 1])
    expect(groupSummary(groups[1])).toBe("Phone bypassed AdGuard Home 1× to 1 address")
    expect(groupSummary(groupEvents([event(1, { kind: "new_device", title: "New Device" })])[0])).toBe("New Device")
  })
})

describe("isProblem", () => {
  it("is true for Flows stopped, a failing Data Source and a message that failed to send", () => {
    expect(isProblem(event(1, { kind: "stopped" }))).toBe(true)
    expect(isProblem(event(1, { kind: "unhealthy" }))).toBe(true)
    const failed = { channel: "c", channelName: "Ops", state: "failed" as const, attempts: 3 }
    expect(isProblem(event(1, { kind: "new_device", deliveries: [failed] }))).toBe(true)
  })

  it("is false for a bypass or a new Device that was delivered", () => {
    expect(isProblem(event(1))).toBe(false)
    expect(isProblem(event(1, { kind: "new_device" }))).toBe(false)
  })
})

describe("repeatedSummary", () => {
  const other = (n: number, over: Partial<NotificationEvent> = {}) => event(n, { subject: "02:00:00:00:00:02", ...over })

  it("merges a DNS bypass for several Devices into one line", () => {
    const lines = byRuleAndKind(groupEvents([event(1), event(2), other(3), other(4)]).map(runOf))
    expect(lines).toHaveLength(1)
    expect(repeatedSummary(lines[0])).toBe("DNS bypasses AdGuard Home: 4× from 2 Devices")
  })

  it("keeps other kinds, whose subjects aren't all Devices, as a line each", () => {
    const over = { rule: "traffic", kind: "over", kindLabel: "Traffic over", title: "Traffic over the limit" }
    const lines = byRuleAndKind(groupEvents([event(1, over), event(2, over), other(3, over), other(4, over)]).map(runOf))
    expect(lines.map((l) => repeatedSummary(l))).toEqual(["Traffic over the limit 2×", "Traffic over the limit 2×"])
  })

  // A gap of over 6 hours starts a new run, so one Device can have several in a day.
  const run = (over: Partial<EventRun>) =>
    digestRun({ rule: "dns", ruleName: "", kind: "bypass", kindLabel: "DNS bypasses AdGuard Home", subject: "02:00:5e:00:00:01", title: "Phone bypasses AdGuard Home", count: 1, newest: "", addresses: 1, problem: false, ...over })
  const texts = (runs: Run[], atLeast?: number) => byRuleAndKind(runs, atLeast).map((l) => repeatedSummary(l))

  it("counts a Device once, however many runs it has", () => {
    const phone = [run({ count: 7, addresses: 2 }), run({ count: 5, title: "Old name bypasses AdGuard Home" })]
    expect(texts(phone)).toEqual(["Phone bypassed AdGuard Home 12×"])
    expect(texts([...phone, run({ subject: "02:00:5e:00:00:02", count: 3 })])).toEqual(["DNS bypasses AdGuard Home: 15× from 2 Devices"])
  })

  it("adds up the runs of a kind that isn't merged", () => {
    const country = { kind: "new_country", kindLabel: "New country", title: "New country", addresses: 0 }
    expect(texts([run({ ...country, count: 5 }), run({ ...country, count: 3 })])).toEqual(["New country 8×"])
  })

  it("leaves out what happened too few times in all", () => {
    expect(texts([run({ count: 2 }), run({ count: 1 }), run({ subject: "02:00:5e:00:00:02", count: 2 })], 3)).toEqual(["Phone bypassed AdGuard Home 3×"])
  })
})
