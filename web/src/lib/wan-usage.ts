import type { WANLoad } from "@/lib/api"
import { byteUnits, formatBitsPerSecond } from "@/lib/format"

export type UsageUnit = { name: "minute" | "5 minutes" | "30 minutes" | "hour" | "day" | "week"; ms?: number }

const minute = 60_000
const hour = 60 * minute
const day = 24 * hour

const units = {
  minute: { name: "minute", ms: minute },
  fiveMinutes: { name: "5 minutes", ms: 5 * minute },
  thirtyMinutes: { name: "30 minutes", ms: 30 * minute },
  hour: { name: "hour", ms: hour },
  day: { name: "day" },
  week: { name: "week" },
} satisfies Record<string, UsageUnit>

/** The longest range each bar size serves, matching the range presets (15m, 1h, 6h, 24h, 7d, 30d, 90d). */
const unitByRange: [maxRangeMs: number, unit: UsageUnit][] = [
  [15 * minute, units.minute],
  [hour, units.fiveMinutes],
  [6 * hour, units.thirtyMinutes],
  [day, units.hour],
  [7 * day, units.day],
  [30 * day, units.day],
  [Infinity, units.week],
]

/** The bar size for a range, from one table keyed by the range's length. */
export function usageUnit(rangeMs: number): UsageUnit {
  return unitByRange.find(([max]) => rangeMs <= max)![1]
}

export type UsageBucket = { start: number; end: number; inBytes: number; outBytes: number; partial: boolean }

/** The start of the bucket holding `t`, on the local clock: days at midnight, weeks on Monday. */
function bucketStart(t: number, unit: UsageUnit): number {
  const d = new Date(t)
  if (unit.ms !== undefined) {
    d.setSeconds(0, 0)
    if (unit.ms < hour) d.setMinutes(Math.floor(d.getMinutes() / (unit.ms / minute)) * (unit.ms / minute))
    else d.setMinutes(0)
    return d.getTime()
  }
  d.setHours(0, 0, 0, 0)
  if (unit.name === "week") d.setDate(d.getDate() - ((d.getDay() + 6) % 7))
  return d.getTime()
}

/** The start of the bucket after the one starting at `start`; days and weeks follow the calendar, so they survive clock changes. */
function nextStart(start: number, unit: UsageUnit): number {
  if (unit.ms !== undefined) return start + unit.ms
  const d = new Date(start)
  d.setDate(d.getDate() + (unit.name === "week" ? 7 : 1))
  return d.getTime()
}

/** Sums points into buckets of `unit` in local time, one per unit from the one holding `from` to the one holding `to`, empty ones included with zero bytes. partial: the bucket reaches past `from` or `to`. */
export function usageBuckets(points: WANLoad["points"], from: number, to: number, unit: UsageUnit): UsageBucket[] {
  const buckets: UsageBucket[] = []
  const byStart = new Map<number, UsageBucket>()
  for (let start = bucketStart(from, unit); start <= to;) {
    const end = nextStart(start, unit)
    const b = { start, end, inBytes: 0, outBytes: 0, partial: start < from || end > to }
    buckets.push(b)
    byStart.set(start, b)
    start = end
  }
  for (const p of points) {
    const b = byStart.get(bucketStart(new Date(p.t).getTime(), unit))
    if (!b) continue
    b.inBytes += p.inBytes
    b.outBytes += p.outBytes
  }
  return buckets
}

const clock = (t: number) => new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
const date = (t: number) => new Date(t).toLocaleDateString([], { day: "numeric", month: "short" })
const weekday = (t: number) => new Date(t).toLocaleDateString([], { weekday: "short" })

/** A short name for a bucket: "20:00", "Sat", "Sat 22 Nov" or "Week of 17 Nov", by bar size and range. */
export function bucketLabel(b: UsageBucket, unit: UsageUnit, rangeMs: number): string {
  if (unit.ms !== undefined) return clock(b.start)
  if (unit.name === "week") return `Week of ${date(b.start)}`
  return rangeMs <= 7 * day ? weekday(b.start) : `${weekday(b.start)} ${date(b.start)}`
}

/** A bucket's name for a tooltip: bars under a day give the date and the whole span; days and weeks always give the date. */
export function bucketTitle(b: UsageBucket, unit: UsageUnit): string {
  if (unit.ms !== undefined) return `${weekday(b.start)} ${date(b.start)}, ${clock(b.start)}–${clock(b.end)}`
  return unit.name === "week" ? `Week of ${date(b.start)}` : `${weekday(b.start)} ${date(b.start)}`
}

/** A byte axis up to max in round steps of the largest unit max reaches, so it reads 0, 200, 400, 600 GiB rather than 0, 140, 279, 419 GiB. */
export function byteAxis(max: number): { ticks: number[]; format: (v: number) => string } {
  if (max <= 0) return { ticks: [0], format: () => "0 B" }
  const power = Math.min(Math.floor(Math.log(max) / Math.log(1024)), byteUnits.length - 1)
  const base = 1024 ** power
  const raw = max / base / 4
  const p = 10 ** Math.floor(Math.log10(raw))
  const step = [1, 2, 2.5, 5, 10].find((m) => m * p >= raw)! * p * base
  return {
    ticks: Array.from({ length: Math.ceil(max / step) + 1 }, (_, i) => i * step),
    format: (v) => (v === 0 ? "0" : `${Number((v / base).toFixed(2))} ${byteUnits[power]}`),
  }
}

/** How close to a line's speed the traffic must come before the chart draws it. Below
 * this, the line would squash the traffic into the bottom of the chart. */
export const lineShownFrom = 1 / 3

export type LineLimit = { value: number; label: string; side?: "below" }

/**
 * The line's speed as dashed levels on a chart whose highest point is `peak`: one when both
 * directions match, else each label on the far side of its own line. A level stays off the
 * chart until the traffic reaches a third of it, so the axis fits the traffic instead.
 */
export function lineLimits(down: number, up: number, peak: number): LineLimit[] {
  const shown = (v: number) => v > 0 && (peak === 0 || peak >= v * lineShownFrom)
  if (down === up) return shown(down) ? [{ value: down, label: `Line ${formatBitsPerSecond(down)}` }] : []
  const levels = [
    { value: down, label: `Line down ${formatBitsPerSecond(down)}` },
    { value: up, label: `Line up ${formatBitsPerSecond(up)}` },
  ].filter((l) => shown(l.value))
  const lowest = Math.min(...levels.map((l) => l.value))
  return levels.map((l) => (levels.length > 1 && l.value === lowest ? { ...l, side: "below" as const } : l))
}

export type Direction = "in" | "out"

type RatePoint = Pick<WANLoad["points"][number], "inBps" | "outBps" | "peakInBps" | "peakOutBps">

/** Whether any point carries its step's busiest minute. */
export function hasPeakMinutes(points: RatePoint[]): boolean {
  return points.some((p) => p.peakInBps !== undefined || p.peakOutBps !== undefined)
}

/** The highest rate of a direction over the points: the busiest minute where a point has one, else its step's average. */
export function peakRate(points: RatePoint[], direction: Direction): number {
  return Math.max(
    0,
    ...points.map((p) => (direction === "in" ? Math.max(p.inBps, p.peakInBps ?? 0) : Math.max(p.outBps, p.peakOutBps ?? 0))),
  )
}

/** Average rates over a window, from the router's counters (SNMP) and from Flows, in bits per second. */
export type WindowCoverage = { downBps: number; upBps: number; flowDownBps: number; flowUpBps: number }

/** The WAN's average rates over [from, to), taking the points whose step starts inside it; zeros when none do. */
export function windowCoverage(wan: Pick<WANLoad, "points">, from: number, to: number): WindowCoverage {
  const inside = wan.points.filter((p) => {
    const t = new Date(p.t).getTime()
    return t >= from && t < to
  })
  const mean = (f: (p: WANLoad["points"][number]) => number) =>
    inside.length === 0 ? 0 : inside.reduce((n, p) => n + f(p), 0) / inside.length
  return {
    downBps: mean((p) => p.inBps),
    upBps: mean((p) => p.outBps),
    flowDownBps: mean((p) => p.flowInBps ?? 0),
    flowUpBps: mean((p) => p.flowOutBps ?? 0),
  }
}

/** Below this share of the counters' traffic, Flows are said to miss a lot. */
export const lowFlowShare = 0.6

/** The share (0 to 1) of the counters' traffic that Flows account for in both directions together; undefined with no traffic. */
export function flowShare(c: WindowCoverage): number | undefined {
  const total = c.downBps + c.upBps
  return total > 0 ? Math.min(1, (c.flowDownBps + c.flowUpBps) / total) : undefined
}

/** The share of the whole chart's traffic that Flows account for, leaving out the end that Flows may still arrive for. */
export function chartFlowShare(wan: Pick<WANLoad, "points" | "flows" | "flowsIncompleteFrom" | "stepSeconds">): number | undefined {
  if (!wan.flows) return undefined
  const settled = wan.flowsIncompleteFrom === undefined ? Infinity : new Date(wan.flowsIncompleteFrom).getTime()
  // A step counts when all of it is before the unsettled end.
  return flowShare(windowCoverage(wan, -Infinity, settled - wan.stepSeconds * 1000 + 1))
}
