import { keepPreviousData, useQuery } from "@tanstack/react-query"
import { useRef } from "react"
import { Bar, BarChart, CartesianGrid, ReferenceArea, XAxis, YAxis } from "recharts"

import { QueryError } from "@/components/page"
import { Refreshing } from "@/components/refreshing"
import { ChartContainer, ChartTooltip, ChartTooltipContent, type ChartConfig } from "@/components/ui/chart"
import { WindowPopover } from "@/components/window-popover"
import { useChartSelection } from "@/hooks/use-chart-selection"
import { SM, useMinWidth } from "@/hooks/use-min-width"
import type { Extent } from "@/lib/chart-selection"
import { formatDateTime, formatNumber, formatSeconds, formatTick, niceTicks, timeTicks } from "@/lib/format"
import {
  fetchLogHistogram,
  histogramPoints,
  logQuery,
  severityColors,
  severityNames,
  type LogView,
  type SeverityName,
} from "@/lib/logs"
import { cn } from "@/lib/utils"
import { pollEvery, resolveRange, type TimeRange, useTimeRange } from "@/lib/time-range"
import type { WindowSubject } from "@/lib/window-pivots"
import { plotPlacement, useWindowSelection, windowPeaks } from "@/lib/window-selection"

const margin = { left: 4, right: 8, top: 8 }
const yAxisWidth = 44

const config: ChartConfig = Object.fromEntries(severityNames.map((s) => [s, { label: s, color: severityColors[s] }]))

/** A step as the note under the chart says it: "minute", "hour", "day", else "5 min" or "30 s". */
const stepPhrase = (s: number) => ({ 60: "minute", 3600: "hour", 86400: "day" })[s] ?? formatSeconds(s)

const lines = (v: number) => `${formatNumber(v)} ${v === 1 ? "line" : "lines"}`

/**
 * The lines that match the Logs page's filters per step over its time range, stacked by severity, the most severe
 * on top. A window picked on it (drag, click, tap or arrow keys) zooms Logs to it or opens Flows and DNS on it;
 * a severity in the legend sets the page's minimum severity, and clicking it again clears it.
 */
/**
 * How often the chart polls: a finished step doesn't change, so a wide range, whose steps are long, polls about
 * once a step (the server cuts the range into at most 120), and never more than every 30 s.
 */
function histogramPollMs(range: TimeRange): number {
  const { from, to } = resolveRange(range)
  return Math.max(30_000, (to.getTime() - from.getTime()) / 120)
}

export function LogHistogram({
  view,
  hideOwn,
  subject,
  onSeverity,
}: {
  view: LogView
  hideOwn?: boolean
  subject: WindowSubject
  onSeverity: (severity: SeverityName | "") => void
}) {
  const { range } = useTimeRange()
  // A phone, where Logs lists its lines as rows, gets the narrow chart too.
  const mobile = !useMinWidth(SM)
  const box = useRef<HTMLDivElement>(null)
  const filters = logQuery(view, undefined, hideOwn).toString()
  const histogram = useQuery({
    queryKey: ["/api/logs", "histogram", range.value, filters],
    // The range is resolved when fetching, so a poll of a preset counts up to now.
    queryFn: ({ signal }) => fetchLogHistogram(logQuery(view, resolveRange(range), hideOwn), signal),
    placeholderData: keepPreviousData,
    refetchInterval: pollEvery(range, histogramPollMs(range)),
  })
  const picked = useWindowSelection()
  const kept = picked.selection

  const h = histogram.data
  const points = h ? histogramPoints(h) : []
  const step = (h?.step ?? 60) * 1000
  const first = points[0]?.time ?? 0
  const end = points.length > 0 ? points[points.length - 1].time + step : 0
  // The last step that ends by the window's end has all its lines; the one after it is still counting.
  const until = h ? new Date(h.to).getTime() : 0
  const extent: Extent | undefined =
    points.length > 0
      ? { first, end, step, lastComplete: points.findLast((p) => p.time + step <= until)?.time ?? first }
      : undefined
  // Stacked from the bottom, so the least severe goes first and the most severe sits on top.
  const shown = [...(h?.series ?? [])].reverse()
  const peaks = kept
    ? windowPeaks(
        points,
        (h?.series ?? []).map((s) => ({ key: s.severity, label: s.severity })),
        kept,
      )
    : []
  const select = useChartSelection({
    extent,
    times: points.map((p) => p.time),
    inset: { left: margin.left + yAxisWidth, right: margin.right },
    selection: picked,
    peaks,
    format: lines,
  })
  const yTicks = niceTicks(Math.max(0, ...points.map((p) => severityNames.reduce((n, s) => n + p[s], 0))), 3)
  const legend = h?.series.map((s) => s.severity) ?? []
  if (view.severity && !legend.includes(view.severity)) legend.push(view.severity)

  if (histogram.isPending) return <div className="h-28 animate-pulse rounded-md bg-muted sm:h-40" aria-hidden />
  if (histogram.isError) return <QueryError title="Couldn't count the lines" error={histogram.error} />
  if (!h || h.series.length === 0) return null

  return (
    <Refreshing loading={histogram.isPlaceholderData}>
      <div ref={box} className="relative w-full min-w-0 rounded-md select-none" {...select.box}>
        <ChartContainer
          config={config}
          className="aspect-auto h-28 w-full min-w-0 sm:h-40 [&_.recharts-responsive-container]:min-w-0"
        >
          <BarChart data={points} margin={margin} barCategoryGap="12%" {...select.chart}>
            <CartesianGrid vertical={false} />
            <XAxis
              dataKey="mid"
              type="number"
              scale="time"
              domain={[first, end]}
              tickLine={false}
              axisLine={false}
              ticks={timeTicks(first, end, mobile ? 3 : 7)}
              tickFormatter={(v: number) => formatTick(v, end - first)}
            />
            <YAxis
              tickLine={false}
              axisLine={false}
              width={yAxisWidth}
              allowDecimals={false}
              {...(yTicks.length > 0 && { domain: [0, yTicks[yTicks.length - 1]], ticks: yTicks })}
              tickFormatter={(v: number) => formatNumber(v)}
            />
            {select.shown && (
              <ReferenceArea
                x1={select.shown.from}
                x2={select.shown.to}
                fill="var(--primary)"
                fillOpacity={0.15}
                stroke="var(--primary)"
                strokeOpacity={0.6}
                ifOverflow="hidden"
              />
            )}
            <ChartTooltip
              content={
                <ChartTooltipContent
                  indicator="dot"
                  labelFormatter={(_, payload) => {
                    const time = payload?.[0]?.payload?.time as number | undefined
                    return time === undefined ? "" : formatDateTime(new Date(time).toISOString())
                  }}
                />
              }
            />
            {shown.map((s) => (
              <Bar
                key={s.severity}
                dataKey={s.severity}
                stackId="lines"
                fill={`var(--color-${s.severity})`}
                isAnimationActive={false}
              />
            ))}
          </BarChart>
        </ChartContainer>
        <p role="status" className="sr-only">
          {select.liveText}
        </p>
        {kept && picked.popoverOpen && !select.dragging && extent && (
          <WindowPopover
            window={kept}
            subject={subject}
            peaks={peaks}
            format={lines}
            style={plotPlacement(
              ((kept.from + kept.to) / 2 - first) / (end - first),
              margin.left + yAxisWidth,
              margin.right,
            )}
            boundary={box}
            onDismiss={picked.dismiss}
            onClear={() => picked.select(null)}
          />
        )}
      </div>
      <div
        className="mt-1 flex flex-wrap items-center gap-x-1 gap-y-1 text-xs"
        role="group"
        aria-label="Minimum severity"
      >
        {legend.map((s) => {
          const active = view.severity === s
          return (
            <button
              key={s}
              type="button"
              aria-pressed={active}
              aria-label={
                active ? `Show every severity, not only ${s} and more severe` : `Show ${s} and more severe lines`
              }
              title={active ? "Show every severity" : `Show ${s} and more severe`}
              onClick={() => onSeverity(active ? "" : s)}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md px-1.5 py-0.5 text-muted-foreground hover:bg-muted hover:text-foreground",
                active && "bg-muted font-medium text-foreground",
              )}
            >
              <span aria-hidden className="size-2 shrink-0 rounded-[2px]" style={{ background: severityColors[s] }} />
              {s}
            </button>
          )
        })}
        <span className="ml-auto text-muted-foreground">
          Lines per {stepPhrase(h.step)}
          {h.cutShort.includes("regexRange") && ", only the newest part of the range: a regex searches less"}
          {h.cutShort.includes("timeout") && ", the oldest may be short: counting ran out of time"}
        </span>
      </div>
    </Refreshing>
  )
}
