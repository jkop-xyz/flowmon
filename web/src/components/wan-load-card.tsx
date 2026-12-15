import { useState } from "react"
import { Link } from "react-router"

import { InfoHint } from "@/components/info-hint"
import { Stat, StatGrid } from "@/components/stat"
import { TrafficChart } from "@/components/traffic-chart"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { UsageChart } from "@/components/usage-chart"
import { WANWindow } from "@/components/wan-window"
import type { Selection } from "@/lib/chart-selection"
import { type WANLoad } from "@/lib/api"
import { formatBitsPerSecond, formatBytes } from "@/lib/format"
import { resolveRange, useTimeRange } from "@/lib/time-range"
import { bucketLabel, hasPeakMinutes, lineLimits, peakRate, usageBuckets, usageUnit, type UsageBucket, type UsageUnit, type Direction } from "@/lib/wan-usage"

type View = "speed" | "data"

const views: { value: View; label: string }[] = [
  { value: "speed", label: "Speed" },
  { value: "data", label: "Data used" },
]

const storageKey = "flowmon-wan-view"

function readStoredView(): View {
  try {
    const stored = localStorage.getItem(storageKey)
    if (stored === "speed" || stored === "data") return stored
  } catch {
    // Storage can be unavailable (private mode, blocked cookies); fall back to Speed.
  }
  return "speed"
}

/** The line's speed in words: one rate when both directions match, else down and up. */
function lineSpeed(down: number, up: number) {
  return down === up ? formatBitsPerSecond(down) : `${formatBitsPerSecond(down)} down, ${formatBitsPerSecond(up)} up`
}

/** Download or upload over the range: the bytes moved, and either the average rate and the highest step or the busiest bucket. */
function UsageStat({
  direction,
  wan,
  view,
  buckets,
  unit,
  rangeMs,
}: {
  direction: Direction
  wan: WANLoad
  view: View
  buckets: UsageBucket[]
  unit: UsageUnit
  rangeMs: number
}) {
  const { total, line } = wan
  const down = direction === "in"
  const bytes = down ? total.inBytes : total.outBytes
  const bytesOf = (b: { inBytes: number; outBytes: number }) => (down ? b.inBytes : b.outBytes)
  const lineBps = down ? line.downBps : line.upBps
  const peak = peakRate(wan.points, direction)
  const busiest = buckets.reduce<UsageBucket | undefined>((a, b) => (a && bytesOf(a) >= bytesOf(b) ? a : b), undefined)
  const meta =
    view === "speed" ? (
      total.seconds > 0 ? (
        <>
          <span className="whitespace-nowrap">
            Average <b className="font-medium text-foreground">{formatBitsPerSecond((bytes * 8) / total.seconds)}</b>
          </span>
          {" · "}
          <span className="whitespace-nowrap">
            peak {wan.stepSeconds > 60 && !hasPeakMinutes(wan.points) ? "hour" : "minute"}{" "}
            <b className="font-medium text-foreground">{formatBitsPerSecond(peak)}</b>
          </span>
          {line.fromSetting && lineBps > 0 && (
            <span className="whitespace-nowrap"> · {Math.round((100 * peak) / lineBps)} % of line</span>
          )}
        </>
      ) : (
        "No data"
      )
    ) : busiest && bytesOf(busiest) > 0 ? (
      <>
        Busiest {unit.name} <b className="font-medium text-foreground">{bucketLabel(busiest, unit, rangeMs)}</b>,{" "}
        <b className="font-medium text-foreground">{formatBytes(bytesOf(busiest))}</b>
      </>
    ) : (
      "No data"
    )
  return (
    <Stat
      label={
        <span className="flex items-center gap-2">
          <span className="size-2 rounded-full" style={{ background: down ? "var(--chart-1)" : "var(--chart-2)" }} />
          {down ? "Downloaded" : "Uploaded"}
        </span>
      }
      value={formatBytes(bytes)}
      footer={<span className="text-muted-foreground tabular-nums">{meta}</span>}
    />
  )
}

/** The WAN's load over the range, from the router's own counters: its speed against the line, or the data used per hour or day. */
export function WANLoadCard({ wan, fetched }: { wan: WANLoad; fetched: number }) {
  const { range, setWindow } = useTimeRange()
  const [view, setViewState] = useState<View>(readStoredView)
  const setView = (next: View) => {
    try {
      localStorage.setItem(storageKey, next)
    } catch {
      // Not remembered; the choice still applies until the page reloads.
    }
    setViewState(next)
  }
  // A selection belongs to the range it was picked in.
  const [picked, setPicked] = useState<{ range: string; window: Selection }>()
  const selection = view === "speed" && picked?.range === range.value ? picked.window : undefined
  const select = (s: Selection | null) => setPicked(s ? { range: range.value, window: s } : undefined)
  const unit = usageUnit(range.ms)
  const { from, to } = resolveRange(range, fetched)
  const buckets = usageBuckets(wan.points, from.getTime(), to.getTime(), unit)
  const names = wan.interfaces.map((i) => `${i.name} on ${i.sourceName}`).join(", ")
  const peak = Math.max(peakRate(wan.points, "in"), peakRate(wan.points, "out"))
  const peaks = hasPeakMinutes(wan.points)
  const limits = wan.line.fromSetting ? lineLimits(wan.line.downBps, wan.line.upBps, peak) : []
  // What the chart's dashed lines (or their absence) mean, in the chart's own note.
  const lineNote =
    limits.length > 0
      ? "Dashed: your line's speed."
      : wan.line.fromSetting
        ? `Scaled to the traffic, well below your line's ${lineSpeed(wan.line.downBps, wan.line.upBps)}.`
        : ""
  const peakNote = peaks ? `The dotted line is each ${wan.stepSeconds === 3600 ? "hour" : "step"}'s busiest minute.` : ""
  return (
    <Card className="min-w-0">
      <CardHeader>
        <CardTitle className="flex items-center gap-1.5">
          WAN load
          <InfoHint title="WAN load">
            From the interface's counters, each minute.
          </InfoHint>
        </CardTitle>
        <CardDescription>
          {names}, {range.phrase}
          {view === "data" && `, per ${unit.name}`}.
          {view !== "data" && limits.length === 0 && !wan.line.fromSetting && (
            <>
              {" "}
              <Link to="/settings/internet-line" className="underline underline-offset-4">
                Set your line's speed
              </Link>{" "}
              to see how full it is.
            </>
          )}
        </CardDescription>
        <CardAction>
          <div className="flex rounded-md border p-0.5" role="group" aria-label="Show">
            {views.map((v) => (
              <Button
                key={v.value}
                size="sm"
                variant={v.value === view ? "secondary" : "ghost"}
                className="h-7"
                aria-pressed={v.value === view}
                onClick={() => setView(v.value)}
              >
                {v.label}
              </Button>
            ))}
          </div>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <StatGrid className="sm:grid-cols-2">
          {(["in", "out"] as const).map((direction) => (
            <UsageStat
              key={direction}
              direction={direction}
              wan={wan}
              view={view}
              buckets={buckets}
              unit={unit}
              rangeMs={range.ms}
            />
          ))}
        </StatGrid>
        <div className="flex min-w-0 flex-col gap-2">
          {view === "speed" ? (
            <TrafficChart
              points={wan.points.map((p) => ({
                t: p.t,
                down: p.inBps,
                up: p.outBps,
                flowDown: p.flowInBps ?? 0,
                flowUp: p.flowOutBps ?? 0,
                peakDown: p.peakInBps ?? p.inBps,
                peakUp: p.peakOutBps ?? p.outBps,
              }))}
              series={[
                { key: "down", label: "Download", color: "var(--chart-1)" },
                { key: "up", label: "Upload", color: "var(--chart-2)" },
                ...(peaks
                  ? ([
                      { key: "peakDown", label: "Download, busiest minute", color: "var(--chart-1)", variant: "peak" },
                      { key: "peakUp", label: "Upload, busiest minute", color: "var(--chart-2)", variant: "peak" },
                    ] as const)
                  : []),
                ...(wan.flows
                  ? ([
                      { key: "flowDown", label: "Download in Flows", color: "var(--chart-1)", variant: "under" },
                      { key: "flowUp", label: "Upload in Flows", color: "var(--chart-2)", variant: "under" },
                    ] as const)
                  : []),
              ]}
              stepSeconds={wan.stepSeconds}
              rangeMs={range.ms}
              incompleteFrom={fetched - 60_000}
              noun="counters"
              noteExtra={[peakNote, lineNote].filter(Boolean).join(" ") || undefined}
              limits={limits}
              selection={selection}
              onSelect={select}
            />
          ) : (
            <>
              <UsageChart buckets={buckets} unit={unit} rangeMs={range.ms} />
              <p className="text-xs text-muted-foreground">
                Each bar is {/^\d/.test(unit.name) ? "" : unit.name === "hour" ? "an " : "a "}
                {unit.name} of the router's counters.
              </p>
            </>
          )}
          <p className="text-xs text-muted-foreground">
            The router's exact byte counts, so this includes traffic Flows miss, such as hardware-offloaded connections.
            {view === "speed" && " Drag across the chart, or click or tap it, to see who used the line."}
          </p>
        </div>
        {selection && (
          <WANWindow
            wan={wan}
            window={selection}
            onClear={() => select(null)}
            onShowEverywhere={() => setWindow(new Date(selection.from), new Date(selection.to))}
          />
        )}
      </CardContent>
    </Card>
  )
}
