import { ChevronRight, Filter, ListTree } from "lucide-react"
import { useState, type ReactNode } from "react"

import { DeviceLink, IPMenu, LineContext } from "@/components/log-links"
import { NamedSource } from "@/components/named"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { ResponsiveTable } from "@/components/responsive-table"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { useMinWidth } from "@/hooks/use-min-width"
import { formatDateTime } from "@/lib/format"
import { formatLogTime, lineOrigin, severityStyle, type Dimension, type LogLine } from "@/lib/logs"
import { useSourceName } from "@/lib/names"
import { cn } from "@/lib/utils"

/** Which columns fit a table, which starts at 640px: the app or unit from 768px, the host from 1024px, the Device from 1280px (and only when a line has one). */
type Columns = { app: boolean; host: boolean; device: boolean }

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

export function SeverityBadge({ line }: { line: LogLine }) {
  return (
    <Badge variant="outline" className={cn("w-[4.75rem] justify-start", severityStyle[line.severityName].badge)}>
      {line.severityName}
    </Badge>
  )
}

/**
 * Log Lines newest first, each a row: time, severity, host, app or unit, message. A row
 * expands to its whole message and every field. Compact leaves out the host and app columns,
 * for a narrow box such as the Session view; hideHost leaves the host out, for a log that has
 * one host. A phone shows each line as a list row with the whole message.
 */
export function LogTable({ lines, actions, compact, hideHost }: { lines: LogLine[]; actions: LineActions; compact?: boolean; hideHost?: boolean }) {
  const [open, setOpen] = useState<Set<string>>(new Set())
  const cols: Columns = {
    app: useMinWidth(768) && !compact,
    host: useMinWidth(1024) && !compact && !hideHost,
    device: useMinWidth(1280) && !compact && lines.some((l) => l.device),
  }
  const span = 3 + Number(cols.app) + Number(cols.host) + Number(cols.device)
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
      listRow={(line, i) => ({
        // One line for the facts, as the mockup has it: time and severity, then where the line came from.
        title: (
          <span className="flex items-center gap-2">
            <span className="shrink-0 tabular-nums" title={formatDateTime(line.time)}>
              {formatLogTime(line.time, withDate)}
            </span>
            <SeverityBadge line={line} />
            <span className="ml-auto min-w-0 truncate text-sm font-normal text-muted-foreground">
              {[!compact && !hideHost && line.host, lineOrigin(line)].filter(Boolean).join(" · ")}
            </span>
          </span>
        ),
        body: line.message,
        className: cn("border-l-2", severityStyle[line.severityName].stripe),
        onOpen: () => toggle(keys[i]),
        expanded: open.has(keys[i]),
        panel: <LineDetail line={line} actions={actions} />,
      })}
      head={
        <TableRow>
          <TableHead className="w-7"><span className="sr-only">Details</span></TableHead>
          <TableHead className={withDate ? "w-[10.5rem]" : "w-[6.5rem]"}>Time</TableHead>
          <TableHead className="w-[5.75rem]">Severity</TableHead>
          {cols.host && <TableHead className="w-[9rem]">Host</TableHead>}
          {cols.device && <TableHead className="w-[9rem]">Device</TableHead>}
          {cols.app && <TableHead className="w-[11rem]">App or unit</TableHead>}
          <TableHead>Message</TableHead>
        </TableRow>
      }
    >
      {lines.map((line, i) => {
        const key = keys[i]
        return (
          <LogRow
            key={key}
            line={line}
            withDate={withDate}
            cols={cols}
            span={span}
            expanded={open.has(key)}
            onToggle={() => toggle(key)}
            actions={actions}
          />
        )
      })}
    </ResponsiveTable>
  )
}

function LogRow({ line, withDate, cols, span, expanded, onToggle, actions }: { line: LogLine; withDate: boolean; cols: Columns; span: number; expanded: boolean; onToggle: () => void; actions: LineActions }) {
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
        <TableCell className="pr-0">
          <button
            type="button"
            aria-expanded={expanded}
            aria-label={expanded ? "Collapse line" : "Expand line"}
            className="flex size-5 items-center justify-center rounded text-muted-foreground hover:bg-muted"
            onClick={(e) => {
              e.stopPropagation()
              onToggle()
            }}
          >
            <ChevronRight className={cn("size-4 transition-transform", expanded && "rotate-90")} />
          </button>
        </TableCell>
        <TableCell className="font-mono text-xs tabular-nums text-muted-foreground" title={formatDateTime(line.time)}>
          {formatLogTime(line.time, withDate)}
        </TableCell>
        <TableCell>
          <SeverityBadge line={line} />
        </TableCell>
        {cols.host && (
          <TableCell className="truncate" title={line.host}>
            {line.host}
          </TableCell>
        )}
        {cols.device && (
          <TableCell className="truncate" onClick={(e) => e.stopPropagation()}>
            {line.device && <DeviceLink device={line.device} />}
          </TableCell>
        )}
        {cols.app && (
          <TableCell className="truncate font-mono text-xs" title={[line.unit, line.app, line.container].filter(Boolean).join(" · ")}>
            {lineOrigin(line)}
          </TableCell>
        )}
        <TableCell className={cn("font-mono text-xs", expanded ? "whitespace-pre-wrap break-words" : "truncate")}>{line.message}</TableCell>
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
    ...(line.device ? [{ name: "device", value: line.device.mac, node: <DeviceLink key="device" device={line.device} />, filter: () => actions.filterDevice(line.device!.mac) }] : []),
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
      <dl className="grid grid-cols-[minmax(5rem,auto)_minmax(0,1fr)] gap-x-4 gap-y-1 text-xs">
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
