import { useCallback, useState, type CSSProperties } from "react"

import type { Selection } from "@/lib/chart-selection"
import { useTimeRange } from "@/lib/time-range"

/**
 * The window picked on a chart, which belongs to the range it was picked in: a zoom, or another range,
 * clears it. Selecting adds no history entry; only zooming does (see `useTimeRange().setWindow`).
 * Dismissing closes the popover and keeps the window, for whatever else the page shows of it.
 */
export function useWindowSelection() {
  const { range } = useTimeRange()
  const [picked, setPicked] = useState<{ range: string; window: Selection; dismissed: boolean }>()
  const current = picked?.range === range.value ? picked : undefined
  const select = useCallback(
    (s: Selection | null) => setPicked(s ? { range: range.value, window: s, dismissed: false } : undefined),
    [range.value],
  )
  const dismiss = useCallback(() => setPicked((p) => p && { ...p, dismissed: true }), [])
  return { selection: current?.window, popoverOpen: current !== undefined && !current.dismissed, select, dismiss }
}

export type WindowSelection = ReturnType<typeof useWindowSelection>

/** One series' highest value among the points inside a window, as the chart's own `format` reads it. */
export type SeriesPeak = { label: string; value: number }

/** The highest value of each series among the points whose step starts inside the window. */
export function windowPeaks<K extends string>(
  points: ({ time: number } & Record<K, number>)[],
  series: { key: K; label: string }[],
  w: Selection,
): SeriesPeak[] {
  const inside = points.filter((p) => p.time >= w.from && p.time < w.to)
  return series.map((s) => ({ label: s.label, value: Math.max(0, ...inside.map((p) => p[s.key])) }))
}

/** The window's busiest series, as one line: "Peak Download 96 Mbit/s, Upload 4 Mbit/s". */
export function peakSentence(peaks: SeriesPeak[], format: (v: number) => string): string {
  const shown = peaks.filter((p) => p.value > 0)
  return shown.length === 0
    ? "Nothing in this window"
    : `Peak ${shown.map((p) => `${p.label} ${format(p.value)}`).join(", ")}`
}

/**
 * Where a popover sits over a plot, as the custom properties `--popover-left` and `--popover-width` that the
 * popover's wide-screen classes read (on a phone it sits under the chart instead, so the selection stays in view):
 * `center` is the middle of the window as a fraction across the plot, `left` and `right` the px the plot is inset by.
 */
export function plotPlacement(center: number, left: number, right: number): CSSProperties {
  const width = "min(22rem, 100%)"
  const middle = `calc(${left}px + (100% - ${left + right}px) * ${center})`
  return {
    "--popover-width": width,
    "--popover-left": `clamp(0px, calc(${middle} - ${width} / 2), calc(100% - ${width}))`,
  } as CSSProperties
}
