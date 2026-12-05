import { useSearchParams } from "react-router"

import { formatWindow } from "@/lib/format"

export type TimeRange = {
  /** Identity for query keys: a preset's value ("1h"), or "<fromISO>/<toISO>" for a window. */
  value: string
  /** For the picker: "Last hour", or the window, e.g. "5 Dec, 08:55–09:04". */
  label: string
  /** For sentences: "last hour", or the window as in label. */
  phrase: string
  ms: number
  /** Set for an exact window; a preset ends now. */
  window?: { from: Date; to: Date }
}

const minute = 60_000
const hour = 60 * minute
const day = 24 * hour

// The longest preset, and slack for a selection of all of it, snapped to whole hours.
const maxWindowMs = 92 * day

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

function windowRange(from: Date, to: Date): TimeRange {
  const label = formatWindow(from, to)
  return {
    value: `${isoSeconds(from.getTime())}/${isoSeconds(to.getTime())}`,
    label,
    phrase: label,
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

/** `search` with the window set and any preset dropped, for a link that opens another page on that window. */
export function windowSearch(search: string, from: Date, to: Date): string {
  const params = new URLSearchParams(search)
  params.delete("range")
  params.set("from", isoSeconds(Math.floor(from.getTime() / 1000) * 1000))
  params.set("to", isoSeconds(Math.ceil(to.getTime() / 1000) * 1000))
  return `?${params}`
}

/**
 * The global time range, kept in the URL (?range=1h, or ?from=&to= for an exact window)
 * so it survives reloads, is shared by every page and can be linked to. A preset ends
 * now and pages resolve it when they fetch, so polling moves it forward; a window stays put.
 */
export function useTimeRange() {
  const [params, setParams] = useSearchParams()
  const range = parseTimeRange(params)

  const setRange = (next: string) => {
    setParams(
      (prev) => {
        const updated = new URLSearchParams(prev)
        updated.delete("from")
        updated.delete("to")
        if (next === defaultTimeRange) updated.delete("range")
        else updated.set("range", next)
        return updated
      },
      { replace: true },
    )
  }

  const setWindow = (from: Date, to: Date) => {
    setParams((prev) => new URLSearchParams(windowSearch(prev.toString(), from, to)), { replace: true })
  }

  return { range, setRange, setWindow }
}

export function resolveRange(range: TimeRange, now: number = Date.now()) {
  return range.window ?? { from: new Date(now - range.ms), to: new Date(now) }
}
