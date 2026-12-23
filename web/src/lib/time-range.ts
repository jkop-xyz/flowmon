import { useSearchParams } from "react-router"

import { formatWindow } from "@/lib/format"
import { sharedSearch, withShared } from "@/lib/shared-search"

export type TimeRange = {
  /** Identity for query keys: a preset's value ("1h"), or "<fromISO>/<toISO>" for a window. */
  value: string
  /** For the picker: "Last hour", or the window, e.g. "Today 08:55–09:04" or "5 Dec, 08:55–09:04". */
  label: string
  /** For sentences: "last hour", or the window with its date, e.g. "5 Dec, 08:55–09:04". */
  phrase: string
  ms: number
  /** Set for an exact window; a preset ends now. */
  window?: { from: Date; to: Date }
}

const minute = 60_000
const hour = 60 * minute
const day = 24 * hour

/** The longest window: the longest preset. The Custom form, Zoom out and a window in the URL all stop here. */
export const maxWindowMs = 90 * day

const preset = (value: string, label: string, ms: number): TimeRange => ({
  value,
  label,
  phrase: label.toLowerCase(),
  ms,
})

export const timeRangePresets: TimeRange[] = [
  preset("15m", "Last 15 minutes", 15 * minute),
  preset("1h", "Last hour", hour),
  preset("6h", "Last 6 hours", 6 * hour),
  preset("24h", "Last 24 hours", day),
  preset("7d", "Last 7 days", 7 * day),
  preset("30d", "Last 30 days", 30 * day),
  preset("90d", "Last 90 days", 90 * day),
]

export const defaultTimeRange = "1h"

const isoSeconds = (ms: number) => new Date(ms).toISOString().replace(/\.\d+Z$/, "Z")

const isoPattern = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/

function parseInstant(value: string | null): Date | undefined {
  if (!value || !isoPattern.test(value)) return undefined
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? undefined : d
}

/**
 * A window as the URL holds it: out to whole seconds, and no longer than the longest window (a selection of all
 * of the longest chart reaches a step past it, so its start gives way). The one rule for a link and a key.
 */
function windowBounds(from: Date, to: Date): { from: number; to: number } {
  const end = Math.ceil(to.getTime() / 1000) * 1000
  return { from: Math.max(Math.floor(from.getTime() / 1000) * 1000, end - maxWindowMs), to: end }
}

/** The identity a window has as a range (`TimeRange.value`), as the URL holds it, so a query keyed with it is the one the zoomed page asks. */
export function windowKey(from: Date, to: Date): string {
  const w = windowBounds(from, to)
  return `${isoSeconds(w.from)}/${isoSeconds(w.to)}`
}

function windowRange(from: Date, to: Date): TimeRange {
  return {
    value: windowKey(from, to),
    label: formatWindow(from, to, undefined, new Date()),
    phrase: formatWindow(from, to),
    ms: to.getTime() - from.getTime(),
    window: { from, to },
  }
}

/** The range the URL names: a valid ?from=&to= window, else the ?range= preset, else the default. */
export function parseTimeRange(params: URLSearchParams): TimeRange {
  const from = parseInstant(params.get("from"))
  const to = parseInstant(params.get("to"))
  if (from && to && to > from && to.getTime() - from.getTime() <= maxWindowMs) return windowRange(from, to)
  const value = params.get("range") ?? defaultTimeRange
  return timeRangePresets.find((p) => p.value === value) ?? timeRangePresets[1]
}

/** `params` with the window set and any preset dropped. */
function withWindow(params: URLSearchParams, from: Date, to: Date): URLSearchParams {
  const w = windowBounds(from, to)
  return withShared(params, { range: undefined, from: isoSeconds(w.from), to: isoSeconds(w.to) })
}

/** The query of a link that opens another page on a window, with the Exporter picked on the page whose query is `search`. */
export function windowSearch(search: string, from: Date, to: Date): string {
  return `?${withWindow(new URLSearchParams(sharedSearch(search)), from, to)}`
}

/** A window that ended this long ago is settled: the data in it no longer changes, so nothing polls for it. */
const settledAfterMs = 2 * minute

/** Whether the range is an exact window that ended a while ago, so it is not live. */
export function isPastWindow(range: TimeRange, now: number = Date.now()): boolean {
  return range.window !== undefined && range.window.to.getTime() < now - settledAfterMs
}

/** A query's `refetchInterval` for data of a range: `ms`, or none for a window in the past. */
export function pollEvery(range: TimeRange, ms: number): number | false {
  return isPastWindow(range) ? false : ms
}

export type ZoomOut = { preset: string } | { from: Date; to: Date }

/**
 * What "Zoom out" goes to: a preset steps to the next larger preset; a window doubles around its
 * middle. At the live edge, where it can't end after `now`, it starts earlier instead, so it keeps twice
 * its length; it is never longer than the longest window. Undefined at the longest preset, or for a
 * window that can't grow.
 */
export function zoomOutOf(range: TimeRange, now: number = Date.now()): ZoomOut | undefined {
  if (!range.window) {
    const next = timeRangePresets[timeRangePresets.findIndex((p) => p.value === range.value) + 1]
    return next && { preset: next.value }
  }
  const length = range.ms
  const middle = (range.window.from.getTime() + range.window.to.getTime()) / 2
  let to = Math.ceil((middle + length) / 1000) * 1000
  let from = Math.floor((middle - length) / 1000) * 1000
  const latest = Math.floor(now / 1000) * 1000
  if (to > latest) {
    from -= to - latest
    to = latest
  }
  from = Math.max(from, to - maxWindowMs)
  if (from >= range.window.from.getTime() && to <= range.window.to.getTime()) return undefined
  return { from: new Date(from), to: new Date(to) }
}

const pad = (n: number) => String(n).padStart(2, "0")

/** A time as a `datetime-local` input holds it: local time to the minute, "2026-12-17T17:05". */
export function toLocalInput(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const noSuchTime = "That time doesn't exist here: the clocks skip it when they go forward"

/** Whether a local time exists: at the spring change the clocks skip an hour, and a time in it reads as the hour after. */
const exists = (text: string, d: Date) => toLocalInput(d) === text.slice(0, 16)

export type CustomWindow = { window?: { from: Date; to: Date }; errors: { from?: string; to?: string } }

/** A window typed into the Custom form's two `datetime-local` inputs, or what is wrong with each field. */
export function parseCustomWindow(fromText: string, toText: string, now: number = Date.now()): CustomWindow {
  const errors: CustomWindow["errors"] = {}
  const from = fromText ? new Date(fromText) : undefined
  const to = toText ? new Date(toText) : undefined
  if (!from || Number.isNaN(from.getTime())) errors.from = "Enter a start time"
  if (!to || Number.isNaN(to.getTime())) errors.to = "Enter an end time"
  if (errors.from || errors.to || !from || !to) return { errors }
  if (!exists(fromText, from)) errors.from = noSuchTime
  if (!exists(toText, to)) errors.to = noSuchTime
  if (errors.from || errors.to) return { errors }
  if (to.getTime() > now) errors.to = "The end can't be in the future"
  else if (to <= from) errors.to = "The end must be after the start"
  else if (to.getTime() - from.getTime() > maxWindowMs) errors.to = `A window can be at most ${maxWindowMs / day} days long`
  return errors.to ? { errors } : { window: { from, to }, errors }
}

/** The preset a window goes back to when it is made live again: the shortest one that covers its length. */
export function liveLike(range: TimeRange): TimeRange {
  return timeRangePresets.find((p) => p.ms >= range.ms) ?? timeRangePresets[timeRangePresets.length - 1]
}

/**
 * The global time range, kept in the URL (?range=1h, or ?from=&to= for an exact window)
 * so it survives reloads, is shared by every page and can be linked to. A preset ends
 * now and pages resolve it when they fetch, so polling moves it forward; a window stays put,
 * and a window in the past is not polled.
 */
export function useTimeRange() {
  const [params, setParams] = useSearchParams()
  const range = parseTimeRange(params)

  // Choosing a preset replaces the entry, but leaving a window for live adds one, so Back returns to the window.
  const setRange = (next: string, opts: { replace?: boolean } = {}) => {
    setParams(
      (prev) => withShared(prev, { from: undefined, to: undefined, range: next === defaultTimeRange ? undefined : next }),
      { replace: opts.replace ?? true },
    )
  }

  // A window is a step the person can go Back from, unlike a preset.
  const setWindow = (from: Date, to: Date) => {
    setParams((prev) => withWindow(prev, from, to))
  }

  const zoomOut = () => {
    const next = zoomOutOf(range)
    if (!next) return
    if ("preset" in next) setRange(next.preset)
    else setWindow(next.from, next.to)
  }

  return { range, setRange, setWindow, zoomOut, canZoomOut: zoomOutOf(range) !== undefined }
}

export function resolveRange(range: TimeRange, now: number = Date.now()) {
  return range.window ?? { from: new Date(now - range.ms), to: new Date(now) }
}
