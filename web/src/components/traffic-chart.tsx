import { useRef, useState, type KeyboardEvent, type PointerEvent } from "react"
import { Link } from "react-router"
import { Area, AreaChart, CartesianGrid, ReferenceArea, ReferenceLine, XAxis, YAxis } from "recharts"

import { NamedExporter } from "@/components/named"
import { WindowPopover } from "@/components/window-popover"
import {
  ChartContainer,
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@/components/ui/chart"
import { cn } from "@/lib/utils"
import { dragSelection, keySelection, tapSelection, type Extent, type Selection } from "@/lib/chart-selection"
import { classificationHistoryPath } from "@/lib/anchors"
import type { ClassificationChange } from "@/lib/api"
import { formatBitsAxis, formatBitsPerSecond, formatDateTime, formatSeconds, formatTick, niceTicks, timeTicks, formatWindow } from "@/lib/format"
import { peakSentence, plotPlacement, windowPeaks, useWindowSelection } from "@/lib/window-selection"
import type { WindowSubject } from "@/lib/window-pivots"

/**
 * One line on the chart: a field of each point, in bits per second. An "under" series is only a
 * flat fill behind the others, for the part of a total that something else accounts for. A "peak"
 * series is a thin dashed line over the others, for the busiest minute of each step.
 */
export type TrafficSeries<K extends string> = { key: K; label: string; color: string; variant?: "under" | "peak" }

const margin = { left: 8, right: 8, top: 8 }
const yAxisWidth = 88

/** Steps either side of a tap, which is less exact than a click. */
const tapAround = 2

/** Legend swatches that look like the series: a faint fill, or a dotted line. */
const legendIcons = {
  under: (color: string) =>
    function UnderSwatch() {
      return <span className="size-2 shrink-0 rounded-[2px]" style={{ background: color, opacity: 0.35 }} />
    },
  peak: (color: string) =>
    function PeakSwatch() {
      return <span className="h-0 w-3 shrink-0 border-t border-dashed" style={{ borderColor: color }} />
    },
}

/** Recharts' active point as a data index; recharts 3 gives it as a string, such as "12". */
const pointIndex = (state: { activeTooltipIndex?: unknown }) => {
  const i = Number(state.activeTooltipIndex ?? NaN)
  return Number.isInteger(i) && i >= 0 ? i : undefined
}

/**
 * Traffic over time as overlapping areas, one per series. The end of the range that may
 * still change is shaded, and classification changes are dashed lines.
 */
export function TrafficChart<K extends string>({
  points,
  series,
  stepSeconds,
  rangeMs,
  incompleteFrom,
  changes = [],
  format = formatBitsPerSecond,
  noun = "Flows",
  restarts = [],
  limits = [],
  note = true,
  noteExtra,
  compact = false,
  fill = false,
  selectable,
  selection,
  onSelect,
}: {
  points: ({ t: string } & Record<K, number>)[]
  series: TrafficSeries<K>[]
  stepSeconds: number
  rangeMs: number
  incompleteFrom: number
  changes?: ClassificationChange[]
  /** How values read on the axis and in the tooltip; bits per second by default. */
  format?: (v: number) => string
  /** What the chart counts, for its notes: "Flows" by default. */
  noun?: string
  /** When the device restarted, marked as solid lines. */
  restarts?: string[]
  /** Levels drawn as dashed lines across the chart, such as a line's speed. The label sits
   * above its line unless `side` is "below", so two close levels can keep apart. */
  limits?: { value: number; label: string; side?: "above" | "below" }[]
  /** Whether to explain the points and the shaded end below the chart. */
  note?: boolean
  /** A sentence added to the note, such as what a dotted series shows. */
  noteExtra?: string
  /** A shorter chart with fewer time ticks, for a narrow card. */
  compact?: boolean
  /** Grow from the usual height to fill its parent, a flex column: for a card that a
   * taller one beside it stretches. */
  fill?: boolean
  /**
   * Makes the chart selectable (drag or click, tap, or the arrow keys), with a popover on the window to zoom
   * every card to it or open Flows, Logs and DNS on it. `subject` is what the page is about.
   */
  selectable?: { subject: WindowSubject }
  /** The selection, when the page keeps it (with `onSelect`) to show more than the popover does. */
  selection?: Selection
  /** Called with the window picked, or null to clear it. Without `selection`, the chart keeps it itself. */
  onSelect?: (s: Selection | null) => void
}) {
  const own = useWindowSelection()
  const kept = onSelect ? selection : own.selection
  const pick = onSelect ?? (selectable ? own.select : undefined)
  const config: ChartConfig = Object.fromEntries(
    series.map((s) => [s.key, { label: s.label, color: s.color, icon: s.variant && legendIcons[s.variant](s.color) }]),
  )
  const data = points.map((p) => ({ ...p, time: new Date(p.t).getTime() }))
  const empty = points.every((p) => series.every((s) => p[s.key] === 0))
  const last = data.length > 0 ? data[data.length - 1].time : 0
  const end = last + stepSeconds * 1000
  const shadeFrom = Math.max(incompleteFrom - stepSeconds * 1000, data[0]?.time ?? 0)
  const extent: Extent | undefined =
    data.length > 0
      ? {
          first: data[0].time,
          end,
          step: stepSeconds * 1000,
          lastComplete: [...data].reverse().find((d) => d.time < shadeFrom)?.time ?? last,
        }
      : undefined
  // A drag in progress: where it began and the window it covers so far.
  const anchor = useRef<number | undefined>(undefined)
  const [preview, setPreview] = useState<Selection>()
  // A touch is followed by emulated mouse events that would replace the tap's wider window.
  const touchedAt = useRef(0)
  const shown = preview ?? kept
  const hover = (state: { activeTooltipIndex?: unknown }) => {
    const i = pointIndex(state)
    return i === undefined ? undefined : data[i]?.time
  }
  const finish = () => {
    if (preview) pick?.(preview)
    anchor.current = undefined
    setPreview(undefined)
  }
  const selecting = pick && extent
  const handlers = selecting
    ? {
        onMouseDown: (state: { activeTooltipIndex?: unknown }, event: { timeStamp: number }) => {
          const t = hover(state)
          if (event.timeStamp - touchedAt.current < 800 || t === undefined) return
          anchor.current = t
          setPreview(dragSelection(t, t, extent))
        },
        onMouseMove: (state: { activeTooltipIndex?: unknown }) => {
          const t = hover(state)
          if (anchor.current !== undefined && t !== undefined) setPreview(dragSelection(anchor.current, t, extent))
        },
        onMouseUp: finish,
        onMouseLeave: finish,
      }
    : undefined
  // Recharts 3 doesn't say which point a touch is on, so a tap is placed from its x
  // across the plot: the chart's width less the margins and the y axis.
  const tapStart = useRef<{ x: number; y: number }>(undefined)
  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    if (e.pointerType === "touch") tapStart.current = { x: e.clientX, y: e.clientY }
  }
  const onPointerUp = (e: PointerEvent<HTMLDivElement>) => {
    const start = tapStart.current
    tapStart.current = undefined
    if (e.pointerType !== "touch" || !selecting || !start) return
    touchedAt.current = e.timeStamp
    if (Math.hypot(e.clientX - start.x, e.clientY - start.y) > 10) return // a scroll, not a tap
    const surface = e.currentTarget.querySelector(".recharts-surface")?.getBoundingClientRect()
    if (!surface) return
    const left = surface.left + margin.left + yAxisWidth
    const right = surface.right - margin.right
    if (e.clientX < left || e.clientX > right) return
    const t = extent.first + ((e.clientX - left) / (right - left)) * (extent.end - extent.first)
    const point = [...data].reverse().find((d) => d.time <= t)
    if (point) pick(tapSelection(point.time, extent, tapAround))
  }
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (!selecting) return
    if (e.key === "Escape") {
      if (kept) pick(null)
      return
    }
    const next = keySelection(kept ?? null, e.key, e.shiftKey, extent)
    if (!next) return
    e.preventDefault()
    pick(next)
  }
  const selectedPeaks = kept
    ? windowPeaks(data, series.filter((s) => s.variant === undefined), kept)
    : []
  const yTicks = niceTicks(Math.max(0, ...points.flatMap((p) => series.map((s) => p[s.key])), ...limits.map((l) => l.value)))

  return (
    <div
      className={cn(
        "relative w-full min-w-0 rounded-md",
        fill && "flex flex-1 flex-col",
        pick && "select-none",
      )}
      {...(pick && {
        tabIndex: 0,
        role: "group",
        "aria-label": "Chart. Use the left and right arrow keys to select a time window, Shift to extend it, Escape to clear.",
        onKeyDown,
        onPointerDown,
        onPointerUp,
      })}
    >
      <ChartContainer
        config={config}
        className={cn(
          "aspect-auto w-full min-w-0 [&_.recharts-responsive-container]:min-w-0",
          compact ? "h-44" : fill ? "min-h-72 flex-1" : "h-72",
        )}
      >
        <AreaChart data={data} margin={margin} {...handlers}>
          <defs>
            {series.filter((s) => s.variant === undefined).map((s) => (
              <linearGradient key={s.key} id={`fill-${s.key}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="5%" stopColor={`var(--color-${s.key})`} stopOpacity={0.5} />
                <stop offset="95%" stopColor={`var(--color-${s.key})`} stopOpacity={0.05} />
              </linearGradient>
            ))}
          </defs>
          <CartesianGrid vertical={false} />
          <XAxis
            dataKey="time"
            type="number"
            scale="time"
            domain={[data[0]?.time ?? 0, end]}
            tickLine={false}
            axisLine={false}
            ticks={data.length > 0 ? timeTicks(data[0].time, end, compact ? 4 : 7) : []}
            tickFormatter={(v: number) => formatTick(v, rangeMs)}
          />
          <YAxis
            tickLine={false}
            axisLine={false}
            width={yAxisWidth}
            {...(yTicks.length > 0 && { domain: [0, yTicks[yTicks.length - 1]], ticks: yTicks })}
            tickFormatter={(v: number) => (format === formatBitsPerSecond ? formatBitsAxis(v) : format(v))}
          />
          {end > shadeFrom && (
            <ReferenceArea x1={shadeFrom} x2={end} fill="var(--muted-foreground)" fillOpacity={0.08} ifOverflow="hidden" />
          )}
          {shown && (
            <ReferenceArea
              x1={shown.from}
              x2={shown.to}
              fill="var(--primary)"
              fillOpacity={0.15}
              stroke="var(--primary)"
              strokeOpacity={0.6}
              ifOverflow="hidden"
            />
          )}
          {changes.map((c) => (
            <ReferenceLine
              key={`${c.exporter}/${c.t}`}
              x={new Date(c.t).getTime()}
              stroke="var(--muted-foreground)"
              strokeDasharray="4 4"
            />
          ))}
          {limits.map((l) => (
            <ReferenceLine
              key={l.label}
              y={l.value}
              stroke="var(--muted-foreground)"
              strokeDasharray="6 4"
              ifOverflow="extendDomain"
              label={{
                value: l.label,
                position: l.side === "below" ? "insideBottomRight" : "insideTopRight",
                fill: "var(--muted-foreground)",
                fontSize: 11,
              }}
            />
          ))}
          {restarts.map((t) => (
            <ReferenceLine
              key={t}
              x={new Date(t).getTime()}
              stroke="var(--warning)"
              ifOverflow="hidden"
              label={{ value: "Restart", position: "insideTopRight", fill: "var(--warning-foreground)", fontSize: 11 }}
            />
          ))}
          <ChartTooltip
            content={
              <ChartTooltipContent
                indicator="dot"
                labelFormatter={(_, payload) => {
                  const time = payload?.[0]?.payload?.time as number | undefined
                  if (time === undefined) return ""
                  const label = formatDateTime(new Date(time).toISOString())
                  return time + stepSeconds * 1000 > incompleteFrom ? `${label} (incomplete)` : label
                }}
                formatter={(value, name) => (
                  <div className="flex w-full items-center justify-between gap-4">
                    <span className="text-muted-foreground">{config[String(name)]?.label ?? name}</span>
                    <span className="font-mono tabular-nums">{format(Number(value))}</span>
                  </div>
                )}
              />
            }
          />
          {[
            ...series.filter((s) => s.variant === "under"),
            ...series.filter((s) => s.variant === undefined),
            ...series.filter((s) => s.variant === "peak"),
          ].map((s) =>
            s.variant === "under" ? (
              <Area
                key={s.key}
                dataKey={s.key}
                type="monotone"
                stroke="none"
                fill={`var(--color-${s.key})`}
                fillOpacity={0.3}
                isAnimationActive={false}
              />
            ) : s.variant === "peak" ? (
              <Area
                key={s.key}
                dataKey={s.key}
                type="monotone"
                stroke={`var(--color-${s.key})`}
                fill="none"
                strokeWidth={1}
                strokeDasharray="3 3"
                isAnimationActive={false}
              />
            ) : (
              <Area
                key={s.key}
                dataKey={s.key}
                type="monotone"
                stroke={`var(--color-${s.key})`}
                fill={`url(#fill-${s.key})`}
                strokeWidth={1.5}
                isAnimationActive={false}
              />
            ),
          )}
          <ChartLegend content={<ChartLegendContent />} />
        </AreaChart>
      </ChartContainer>
      {selectable && pick && (
        <p role="status" className="sr-only">
          {kept && !preview
            ? `Selected ${formatWindow(new Date(kept.from), new Date(kept.to))}. ${peakSentence(selectedPeaks, format)}. Press Tab for what to do with it.`
            : ""}
        </p>
      )}
      {selectable && pick && kept && !preview && extent && (
        <WindowPopover
          window={kept}
          subject={selectable.subject}
          peaks={selectedPeaks}
          format={format}
          style={plotPlacement(((kept.from + kept.to) / 2 - extent.first) / (extent.end - extent.first), margin.left + yAxisWidth, margin.right)}
          onClose={() => pick(null)}
        />
      )}
      {empty && (
        <p className="pointer-events-none absolute inset-0 flex items-center justify-center text-sm text-muted-foreground">
          No {noun} in this time range yet.
        </p>
      )}
      {note && (
        <p className="mt-2 text-xs text-muted-foreground">
          Each point averages {formatSeconds(stepSeconds)}.{noteExtra && ` ${noteExtra}`} The shaded end is incomplete:{" "}
          {noun} for it may still arrive.
          {selectable && !onSelect && " Drag across the chart, or click it, to pick a window."}
        </p>
      )}
      {restarts.length > 0 && (
        <p className="mt-1 text-xs text-muted-foreground">
          {restarts.length === 1
            ? "The device restarted at the marked line"
            : `The device restarted ${restarts.length} times, at the marked lines`}
          .
        </p>
      )}
      {changes.length > 0 && <ChangesNote changes={changes} />}
    </div>
  )
}

/** One line about the dashed lines, linking to where each change is listed and can be removed. */
function ChangesNote({ changes }: { changes: ClassificationChange[] }) {
  const exporters = [...new Set(changes.map((c) => c.exporter))]
  const to = exporters.length === 1 ? classificationHistoryPath(exporters[0]) : "/sources"
  const n = changes.length
  return (
    <p className="mt-1 text-xs text-muted-foreground">
      {n === 1 ? "The dashed line marks a classification change" : `The ${n} dashed lines mark classification changes`}
      {exporters.length === 1 && (
        <>
          {" "}
          of Exporter <NamedExporter address={exporters[0]} className="underline" />
        </>
      )}
      .{" "}
      <Link to={to} className="underline underline-offset-2 hover:text-foreground">
        See the classification history
      </Link>
    </p>
  )
}
