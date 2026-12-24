import { ChevronRight, Filter, ListTree } from "lucide-react"
import { useState, type ReactElement, type ReactNode } from "react"

import { DeviceLink, IPMenu, LineContext } from "@/components/log-links"
import { NamedSource } from "@/components/named"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { ResponsiveTable } from "@/components/responsive-table"
import { TableCell, TableRow } from "@/components/ui/table"
import { LG, MD, SM, useMinWidth, XL, XXL } from "@/hooks/use-min-width"
import { formatDateTime } from "@/lib/format"
import { formatLogTime, lineOrigin, matchOutsideMessage, severityStyle, type Dimension, type LogLine } from "@/lib/logs"
import { useSourceName } from "@/lib/names"
import { cn } from "@/lib/utils"

type Origin = "host" | "source" | "device"

/**
 * Which columns that say where a line came from fit a table, which starts at 640px: the app or
 * unit from 768px, then the host, the Data Source and the Device, one more from each of 1024px,
 * 1280px and 1536px. A column no line has anything for makes room for the next.
 */
function useOrigins(lines: LogLine[], { compact, hideHost }: { compact?: boolean; hideHost?: boolean }) {
  const md = useMinWidth(MD)
  const fit = [useMinWidth(LG), useMinWidth(XL), useMinWidth(XXL)].filter(Boolean).length
  const app = lines.some((l) => lineOrigin(l))
  const origins: Origin[] = ["host", "source"]
  if (lines.some((l) => l.device)) origins.push("device")
  // A log with one host, Flowmon's own, has one Data Source too.
  const shown = compact || hideHost ? [] : origins.slice(0, fit + (app || fit === 0 ? 0 : 1))
  return { app: md && !compact && app, shows: (o: Origin) => shown.includes(o) }
}

/** Where a line came from, for a phone: its app or unit, else its Data Source. */
function Whence({ line, host, among }: { line: LogLine; host: boolean; among: string[] }) {
  const source = useSourceName(line.source, among)
  return [host && line.host, lineOrigin(line) || (host && source.text)].filter(Boolean).join(" · ")
}

/** What a user can do from a line: narrow the view to one of its values, or open its Session. */
export type LineActions = {
  filterDimension: (dim: Dimension, value: string) => void
  filterField: (name: string, value: string) => void
  filterTrace: (traceId: string) => void
  /** Narrow to the lines that name an address (a sender, a field known to hold an IP, or the message). */
  filterMention: (address: string) => void
  filterDevice: (mac: string) => void
  showSession: (spanId: string) => void
}

/** A key for each line that holds while lines arrive at the top: its own text, and how many identical ones came before. */
function lineKeys(lines: LogLine[]): string[] {
  const seen = new Map<string, number>()
  return lines.map((l) => {
    const base = `${l.time}|${l.received}|${l.source}|${l.host}|${l.app}|${l.unit}|${l.message}`
    const n = seen.get(base) ?? 0
    seen.set(base, n + 1)
    return `${base}#${n}`
  })
}

/** `fit` sizes it to its word, for a phone's line; a table's column keeps every badge one width. */
export function SeverityBadge({ line, fit }: { line: LogLine; fit?: boolean }) {
  return (
    <Badge variant="outline" className={cn(fit ? "w-auto" : "w-[4.75rem]", "justify-start", severityStyle[line.severityName].badge)}>
      {line.severityName}
    </Badge>
  )
}

/**
 * Log Lines newest first, each a row: time, severity, where it came from, message. A row
 * expands to its whole message and every field. Compact leaves out where lines came from,
 * for a narrow box such as the Session view; hideHost leaves out the host and Data Source, for
 * a log that has one of each. A phone shows each line as a list row with the whole message.
 * `anywhere` is the text searched for in every field: a row that shows it nowhere says where it is.
 */
export function LogTable({ lines, actions, compact, hideHost, anywhere = "" }: { lines: LogLine[]; actions: LineActions; compact?: boolean; hideHost?: boolean; anywhere?: string }) {
  const [open, setOpen] = useState<Set<string>>(new Set())
  const cols = useOrigins(lines, { compact, hideHost })
  const phone = !useMinWidth(SM)
  const showsHost = phone ? !compact && !hideHost : cols.shows("host")
  const showsApp = phone || cols.app
  // So that deleted Data Sources can be told apart.
  const sourceIds = [...new Set(lines.map((l) => l.source))]
  const keys = lineKeys(lines)
  // Lines of more than a day show their date.
  const withDate = lines.length > 1 && new Date(lines[0].time).getTime() - new Date(lines[lines.length - 1].time).getTime() > 12 * 3_600_000
  const toggle = (key: string) =>
    setOpen((prev) => {
      const next = new Set(prev)
      if (!next.delete(key)) next.add(key)
      return next
    })

  return (
    <ResponsiveTable
      label="Log lines"
      className="table-fixed"
      rows={lines}
      rowKey={(_, i) => keys[i]}
      columns={[
        {
          // One line for the facts on a phone, as the mockup has it: time and severity, then where the line came from.
          // Where it came from is never cut: too long for the line, it wraps under the time. The time is
          // small and the badge its word's width, so a usual "host · app" fits on the line.
          id: "summary",
          header: "Line",
          desktop: false,
          cell: (line) => (
            <span className="flex flex-wrap items-center gap-x-2 whitespace-normal">
              <span className="shrink-0 text-sm tabular-nums" title={formatDateTime(line.time)}>
                {formatLogTime(line.time, withDate)}
              </span>
              <SeverityBadge line={line} fit />
              <span className="ml-auto min-w-0 text-sm font-normal break-words text-muted-foreground">
                <Whence line={line} host={!compact && !hideHost} among={sourceIds} />
              </span>
            </span>
          ),
          phone: "title",
        },
        {
          id: "details",
          header: <span className="sr-only">Details</span>,
          th: { className: "w-7" },
          className: "pr-0",
          cell: (_, i) => (
            <button
              type="button"
              aria-expanded={open.has(keys[i])}
              aria-label={open.has(keys[i]) ? "Collapse line" : "Expand line"}
              className="flex size-5 items-center justify-center rounded text-muted-foreground hover:bg-muted"
              onClick={(e) => {
                e.stopPropagation()
                toggle(keys[i])
              }}
            >
              <ChevronRight className={cn("size-4 transition-transform", open.has(keys[i]) && "rotate-90")} />
            </button>
          ),
          phone: "hidden",
        },
        {
          id: "time",
          header: "Time",
          th: { className: withDate ? "w-[12rem]" : "w-[7.5rem]" },
          className: "font-mono tabular-nums text-muted-foreground",
          td: (line) => ({ title: formatDateTime(line.time) }),
          cell: (line) => formatLogTime(line.time, withDate),
          phone: "hidden",
        },
        { id: "severity", header: "Severity", th: { className: "w-[5.75rem]" }, cell: (line) => <SeverityBadge line={line} />, phone: "hidden" },
        cols.shows("host") && {
          id: "host",
          header: "Host",
          th: { className: "w-[9rem]" },
          className: "truncate",
          td: (line) => ({ title: line.host }),
          cell: (line) => line.host,
          phone: "hidden",
        },
        cols.shows("source") && {
          id: "source",
          header: "Data Source",
          th: { className: "w-[10rem]" },
          className: "truncate",
          td: () => ({ onClick: (e) => e.stopPropagation() }),
          cell: (line) => <NamedSource id={line.source} among={sourceIds} short />,
          phone: "hidden",
        },
        cols.shows("device") && {
          id: "device",
          header: "Device",
          th: { className: "w-[9rem]" },
          className: "truncate",
          td: () => ({ onClick: (e) => e.stopPropagation() }),
          cell: (line) => line.device && <DeviceLink device={line.device} sender={line.sender} />,
          phone: "hidden",
        },
        cols.app && {
          id: "app",
          header: "App or unit",
          th: { className: "w-[11rem]" },
          className: "truncate font-mono",
          td: (line) => ({ title: [line.unit, line.app, line.container].filter(Boolean).join(" · ") }),
          cell: (line) => lineOrigin(line),
          phone: "hidden",
        },
        {
          id: "message",
          header: "Message",
          className: "font-mono",
          td: (_, i) => ({ className: open.has(keys[i]) ? "whitespace-pre-wrap break-words" : "truncate" }),
          cell: (line) => {
            const match = matchOutsideMessage(line, anywhere, [showsHost ? line.host : "", showsApp ? lineOrigin(line) : ""])
            if (!match) return line.message
            return (
              <>
                <span className="rounded bg-muted px-1.5 py-0.5 text-muted-foreground">
                  {match.name}: {match.value}
                </span>{" "}
                {line.message}
              </>
            )
          },
          phone: "body",
        },
      ]}
      open={(_, i) => ({ onOpen: () => toggle(keys[i]), expanded: open.has(keys[i]), panel: <LineDetail line={lines[i]} actions={actions} /> })}
      listClassName={(line) => cn("border-l-2", severityStyle[line.severityName].stripe)}
      desktopRow={(line, cells, i) => (
        <LogRow line={line} cells={cells} span={cells.length} expanded={open.has(keys[i])} onToggle={() => toggle(keys[i])} actions={actions} />
      )}
    />
  )
}

/** A line on a desktop: a click on it opens it, to every field of the line in a row under it. */
function LogRow({ line, cells, span, expanded, onToggle, actions }: { line: LogLine; cells: ReactElement[]; span: number; expanded: boolean; onToggle: () => void; actions: LineActions }) {
  const style = severityStyle[line.severityName]
  return (
    <>
      <TableRow
        className={cn("cursor-pointer border-l-2", style.stripe, expanded && "bg-muted/40")}
        onClick={() => {
          // A drag to select text isn't a click on the row.
          if (!window.getSelection()?.toString()) onToggle()
        }}
      >
        {cells}
      </TableRow>
      {expanded && (
        <TableRow className={cn("border-l-2 bg-muted/40 hover:bg-muted/40", style.stripe)}>
          <TableCell />
          <TableCell colSpan={span - 1} className="whitespace-normal pb-4">
            <LineDetail line={line} actions={actions} />
          </TableCell>
        </TableRow>
      )}
    </>
  )
}
/** Every field of a line, each with a "filter on this" action. */
function LineDetail({ line, actions }: { line: LogLine; actions: LineActions }) {
  type Entry = { name: string; value: string; filter?: () => void; label?: string; node?: ReactNode }
  // An address known to be one gets a menu of where to go from it.
  const ipNode = (name: string): ReactNode => {
    const ip = line.ips?.find((x) => x.field === name)
    return ip && <IPMenu ip={ip} time={line.time} onMention={actions.filterMention} />
  }
  const source = useSourceName(line.source)
  const entries: Entry[] = [
    { name: "time", value: formatDateTime(line.time) },
    { name: "received", value: formatDateTime(line.received) },
    {
      name: "source",
      value: line.source,
      label: source.loading ? "this Data Source" : source.text,
      node: <NamedSource key="source" id={line.source} />,
      filter: () => actions.filterDimension("source", line.source),
    },
    { name: "sender", value: line.sender, node: ipNode("sender") },
    ...(line.device ? [{ name: "device", value: line.device.mac, node: <DeviceLink key="device" device={line.device} sender={line.sender} />, filter: () => actions.filterDevice(line.device!.mac) }] : []),
    { name: "host", value: line.host, filter: () => actions.filterDimension("host", line.host) },
    { name: "app", value: line.app, filter: () => actions.filterDimension("app", line.app) },
    { name: "unit", value: line.unit ?? "", filter: () => actions.filterDimension("unit", line.unit!) },
    { name: "container", value: line.container ?? "", filter: () => actions.filterDimension("container", line.container!) },
    { name: "traceId", value: line.traceId ?? "", filter: () => actions.filterTrace(line.traceId!) },
    { name: "spanId", value: line.spanId ?? "" },
    ...Object.entries(line.fields ?? {})
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([name, value]): Entry => ({ name, value, node: ipNode(name), filter: () => actions.filterField(name, value) })),
  ].filter((e) => e.value !== "")

  return (
    <div className="flex flex-col gap-3">
      <LineContext line={line} />
      {line.spanId && (
        <div>
          <Button size="sm" variant="outline" onClick={() => actions.showSession(line.spanId!)}>
            <ListTree />
            Show session
          </Button>
        </div>
      )}
      <dl className="grid grid-cols-[minmax(5rem,auto)_minmax(0,1fr)] gap-x-4 gap-y-1 text-sm">
        {entries.map((e) => (
          <div key={e.name} className="group/field col-span-2 grid grid-cols-subgrid items-start">
            <dt className="text-muted-foreground">{e.name}</dt>
            <dd className="flex min-w-0 items-start gap-1">
              {e.node || <span className="min-w-0 break-all font-mono">{e.value}</span>}
              {e.filter && (
                <Button
                  size="icon-xs"
                  variant="ghost"
                  className="size-5 shrink-0 text-muted-foreground"
                  aria-label={`Filter on ${e.name} ${e.label ?? e.value}`}
                  title="Filter on this"
                  onClick={e.filter}
                >
                  <Filter className="size-3" />
                </Button>
              )}
            </dd>
          </div>
        ))}
      </dl>
    </div>
  )
}
