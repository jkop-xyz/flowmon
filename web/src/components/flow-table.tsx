import { useQuery } from "@tanstack/react-query"
import type { ReactNode } from "react"

import { LocalHostName, NamedExporter, NamedHost, NamedRemote, PlainAddress, RemoteName } from "@/components/named"
import { FlowLogLines } from "@/components/log-link-cards"
import { QueryError, SectionSkeleton } from "@/components/page"
import { ServicePort } from "@/components/service-port"
import { Badge } from "@/components/ui/badge"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { ResponsiveTable, type Column, type TableSort } from "@/components/responsive-table"
import { TableCell, TableRow } from "@/components/ui/table"
import { EstimateMark } from "@/components/estimate"
import { RefreshError } from "@/components/refresh-error"
import { type Direction, type FlowDetail, type FlowItem, type FlowSort } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { directionInfo } from "@/lib/flows"
import { formatBytes, formatDateTime, formatNumber, protocolName } from "@/lib/format"
import { serviceKey, useServiceNames } from "@/lib/services"
import { flowQuery } from "@/lib/queries"
import { SM } from "@/hooks/use-min-width"

const timeFormat = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" })
const dateFormat = new Intl.DateTimeFormat(undefined, { year: "numeric", month: "short", day: "numeric" })
const dayFormat = new Intl.DateTimeFormat(undefined, { weekday: "long", year: "numeric", month: "long", day: "numeric" })

function DirectionLabel({ direction }: { direction: Direction }) {
  const d = directionInfo[direction]
  return (
    <span className="flex items-center gap-1">
      <d.icon className={`size-3.5 ${d.className}`} />
      {d.label}
    </span>
  )
}

function formatDuration(start: string, end: string) {
  const ms = new Date(end).getTime() - new Date(start).getTime()
  if (ms < 1000) return `${ms} ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`
  return `${Math.floor(ms / 60_000)} m ${Math.round((ms % 60_000) / 1000)} s`
}

/** An address with its port, "192.0.2.5:443" or "[2001:db8::5]:443"; a Flow without ports (ICMP) has the address alone. */
function addressPort(address: string, port: number) {
  if (!port) return address
  return address.includes(":") ? `[${address}]:${port}` : `${address}:${port}`
}

/**
 * One end of a Flow: its name over its address and port, which always show, since Flows of
 * one Host often differ only there. The Service column names the port that matters.
 */
function Endpoint({ address, port = 0, children }: { address?: string; port?: number; children?: ReactNode }) {
  // A width limit lets long Host Names truncate (full name on hover) instead of widening the table.
  return (
    <div className="max-w-52 min-w-0">
      {children ?? <span className="block truncate font-mono text-ident">{port ? `${address} port ${port}` : address}</span>}
    </div>
  )
}

/**
 * Raw Flows as a table. With `sort` the sortable headers sort on the server; clicking a row
 * calls onSelect. A phone shows the peer and the bytes on line one, the Local Host and the
 * service on line two, with when it ended under the bytes, and both ends' addresses and ports
 * under that. Without the peer (on the peer's own page) the Local Host leads.
 */
export function FlowTable({
  items,
  sort,
  onSelect,
  hidden = [],
  listBelow = SM,
}: {
  items: FlowItem[]
  sort?: TableSort<FlowSort>
  onSelect?: (item: FlowItem) => void
  /** Column ids to leave out, e.g. "peer" on a Remote IP's page. */
  hidden?: string[]
  /** Below this width the Flows are list rows; Flow Explorer, with every column, passes LG. */
  listBelow?: number
}) {
  const services = useServiceNames(items.map((f) => ({ protocol: f.protocol, port: f.servicePort })))
  // Rows in time order: a divider row carries each day's date and a row only its time.
  const byDay = !sort || sort.by.key === "end"
  const peer = !hidden.includes("peer")
  const service = (f: FlowItem) => <ServicePort protocol={f.protocol} port={f.servicePort} name={services[serviceKey(f.protocol, f.servicePort)]} />
  const day = (f: FlowItem) => dateFormat.format(new Date(f.end))
  const columns: Column<FlowItem, FlowSort>[] = [
    {
      id: "flow",
      header: "Flow",
      desktop: false,
      cell: (f) => {
        const d = directionInfo[f.direction]
        return (
          <span className="flex min-w-0 items-center gap-1.5">
            <d.icon aria-hidden className={`size-3.5 shrink-0 ${d.className}`} />
            <span className="sr-only">{`${d.label}: `}</span>
            <span className="min-w-0 truncate">{peer ? phoneRemote(f) : phoneLocal(f)}</span>
          </span>
        )
      },
      phone: "title",
    },
    {
      id: "about",
      header: "Local Host and service",
      desktop: false,
      cell: (f) =>
        peer ? (
          <span className="flex min-w-0 items-baseline gap-1.5">
            <span className="min-w-0 truncate">{phoneLocal(f)}</span>
            <span aria-hidden>·</span>
            {service(f)}
          </span>
        ) : (
          service(f)
        ),
      phone: "detail",
    },
    {
      id: "end",
      header: "Ended",
      sort: "end",
      // With onSelect the time is the button that opens the Flow, so the keyboard reaches it too.
      cell: (f) => {
        const when = byDay ? timeFormat.format(new Date(f.end)) : shortEnd(f.end)
        const className = "block tabular-nums whitespace-nowrap"
        if (!onSelect) {
          return (
            <span className={className} title={formatDateTime(f.end)}>
              {when}
            </span>
          )
        }
        return (
          <button
            type="button"
            data-open-flow
            className={`${className} rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring`}
            aria-haspopup="dialog"
            aria-label={`Flow that ended ${formatDateTime(f.end)}`}
            onClick={(e) => {
              e.stopPropagation()
              onSelect(f)
            }}
          >
            {when}
          </button>
        )
      },
      phone: "hidden",
    },
    { id: "direction", header: "Direction", cell: (f) => <DirectionLabel direction={f.direction} />, phone: "hidden" },
    {
      id: "local",
      header: "Local Host",
      cell: (f) =>
        f.localHost ? (
          <Endpoint>
            <NamedHost address={f.localHost} port={f.localPort} exporterHost={f.localIsExporterHost} />
          </Endpoint>
        ) : (
          <Endpoint address={f.src} port={f.srcPort} />
        ),
      phone: "hidden",
    },
    {
      id: "peer",
      header: "Peer",
      cell: (f) =>
        !f.peer ? (
          <Endpoint address={f.dst} port={f.dstPort} />
        ) : (
          <Endpoint>
            {f.direction === "internal" ? (
              <NamedHost address={f.peer} port={f.peerPort} />
            ) : (
              <NamedRemote address={f.peer} port={f.peerPort} answer={f.domain} />
            )}
          </Endpoint>
        ),
      phone: "hidden",
    },
    { id: "service", header: "Service", cell: service, phone: "hidden" },
    {
      id: "bytes",
      header: "Bytes",
      sort: "bytes",
      numeric: true,
      cell: (f) => <Sampled rate={f.samplingRate}>{formatBytes(f.bytes)}</Sampled>,
      phone: "value",
    },
    {
      id: "ended",
      header: "Ended",
      desktop: false,
      cell: (f) => (
        <span className="text-xs text-muted-foreground" title={formatDateTime(f.end)}>
          {shortEnd(f.end)}
        </span>
      ),
      phone: "value",
    },
    {
      id: "packets",
      header: "Packets",
      sort: "packets",
      numeric: true,
      cell: (f) => <Sampled rate={f.samplingRate}>{formatNumber(f.packets)}</Sampled>,
      phone: "hidden",
    },
    { id: "duration", header: "Duration", sort: "duration", numeric: true, cell: (f) => formatDuration(f.start, f.end), phone: "hidden" },
    {
      id: "network",
      header: "Remote network",
      cell: (f) => {
        if (f.direction !== "inbound" && f.direction !== "outbound") return null
        const label = [f.country, f.asn ? `AS${f.asn}${f.asnOrg ? ` ${f.asnOrg}` : ""}` : ""].filter(Boolean).join(" · ")
        return (
          <span className="block max-w-40 truncate" title={f.country ? `${countryName(f.country)}${label ? ` · ${label}` : ""}` : label}>
            {label || "Unknown"}
          </span>
        )
      },
      phone: "hidden",
    },
    { id: "exporter", header: "Exporter", cell: (f) => <NamedExporter address={f.exporter} className="block max-w-40 truncate" />, phone: "hidden" },
    { id: "ends", header: "Ends", desktop: false, cell: (f) => <span className="font-mono text-xs text-muted-foreground">{endsLine(f)}</span>, phone: "body" },
  ]

  return (
    <ResponsiveTable
      listBelow={listBelow}
      label="Flows"
      rows={items}
      rowKey={(f, i) => `${f.id}/${i}`}
      columns={columns.filter((c) => !hidden.includes(c.id))}
      sort={sort}
      // A tap on a phone's row opens the Flow, like a click on its table row.
      open={(f) => (onSelect ? { onOpen: () => onSelect(f), opensDialog: true } : {})}
      desktopRow={(f, cells, i) => (
        <>
          {byDay && (i === 0 || day(items[i - 1]) !== day(f)) && (
            <TableRow className="hover:bg-transparent">
              <TableCell colSpan={cells.length} className="bg-muted/50 py-1 text-xs font-medium text-muted-foreground">
                {dayFormat.format(new Date(f.end))}
              </TableCell>
            </TableRow>
          )}
          <TableRow
            className={onSelect ? "cursor-pointer" : undefined}
            onClick={(e) => {
              // Links inside a row open their own page. A click elsewhere focuses the row's button
              // first, so focus comes back to it when the sheet closes.
              if ((e.target as HTMLElement).closest("a") || !onSelect) return
              e.currentTarget.querySelector<HTMLElement>("[data-open-flow]")?.focus()
              onSelect(f)
            }}
          >
            {cells}
          </TableRow>
        </>
      )}
    />
  )
}

/** A Flow's Local Host on a phone, or its source address when it has none. */
const phoneLocal = (f: FlowItem) => (f.localHost ? <LocalHostName address={f.localHost} /> : <PlainAddress value={f.src} />)

/** A Flow's peer on a phone, or its destination address when it has none. */
const phoneRemote = (f: FlowItem) =>
  !f.peer ? (
    <PlainAddress value={f.dst} />
  ) : f.direction === "internal" ? (
    <LocalHostName address={f.peer} />
  ) : (
    <RemoteName address={f.peer} answer={f.domain} />
  )
/** Both ends of a Flow with their ports, the way the traffic went: the Local Host's own address, not one NAT gave it. */
function endsLine(f: FlowItem) {
  if (!f.localHost || !f.peer) return `${addressPort(f.src, f.srcPort)} → ${addressPort(f.dst, f.dstPort)}`
  const local = addressPort(f.localHost, f.localPort)
  const peer = addressPort(f.peer, f.peerPort)
  return f.direction === "inbound" ? `${peer} → ${local}` : `${local} → ${peer}`
}

/** When a Flow ended: the time, with the date before it when that isn't today. */
function shortEnd(iso: string) {
  const end = new Date(iso)
  const time = timeFormat.format(end)
  return end.toDateString() === new Date().toDateString() ? time : `${dateFormat.format(end)} ${time}`
}

/** Everything stored about one Flow, in a side panel. */
export function FlowDetailSheet({ id, onClose }: { id: string | null; onClose: () => void }) {
  const query = useQuery(flowQuery(id))
  return (
    <Sheet open={!!id} onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="w-full overflow-y-auto sm:max-w-2xl data-[side=right]:sm:max-w-2xl">
        <SheetHeader>
          <SheetTitle>Flow</SheetTitle>
          <SheetDescription>Everything stored about it, and every field as the Exporter sent it.</SheetDescription>
        </SheetHeader>
        <div className="flex flex-col gap-6 px-4 pb-6">
          <RefreshError what="the Flow" query={query} />
          {query.isPending ? (
            <SectionSkeleton rows={6} />
          ) : query.isLoadingError ? (
            <QueryError title="Couldn't load the Flow" error={query.error} />
          ) : (
            <FlowDetailView d={query.data} />
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}

/** A count that is an estimate when the Flow was sampled. */
function Sampled({ rate, children }: { rate?: number; children: ReactNode }) {
  if (!rate) return children
  return (
    <span title={`Sampled 1 in ${formatNumber(rate)} packets: an estimate`}>
      <EstimateMark title={`Sampled 1 in ${formatNumber(rate)} packets: an estimate`} /> {children}
    </span>
  )
}

function FlowDetailView({ d }: { d: FlowDetail }) {
  const rows: [string, ReactNode][] = [
    ["Direction", <DirectionLabel key="d" direction={d.direction} />],
    ["Start", formatDateTime(d.start) + (d.timeEstimated ? " (estimated)" : "")],
    ["End", formatDateTime(d.end)],
    ["Received", formatDateTime(d.received)],
    ["Exported", formatDateTime(d.exportTime)],
    ["Source", <span key="s" className="font-mono text-ident">{`${d.src}:${d.srcPort}`}</span>],
    ["Destination", <span key="t" className="font-mono text-ident">{`${d.dst}:${d.dstPort}`}</span>],
  ]
  if (d.postNatSrc || d.postNatDst) {
    rows.push([
      "After NAT",
      <span key="n" className="font-mono text-ident">{`${d.postNatSrc ?? d.src}:${d.postNatSrcPort ?? d.srcPort} → ${d.postNatDst ?? d.dst}:${d.postNatDstPort ?? d.dstPort}`}</span>,
    ])
  }
  rows.push(
    ["Protocol", protocolName(d.protocol)],
    ["Bytes", `${d.samplingRate ? "≈ " : ""}${formatBytes(d.bytes)} (${formatNumber(d.bytes)})`],
    ["Packets", `${d.samplingRate ? "≈ " : ""}${formatNumber(d.packets)}`],
    ...(d.samplingRate
      ? ([
          [
            "Sampling",
            `1 in ${formatNumber(d.samplingRate)} packets. The Exporter counted ${formatNumber(Math.round(d.bytes / d.samplingRate))} bytes in ${formatNumber(Math.round(d.packets / d.samplingRate))} packets; the counts above are scaled up to estimate the real traffic.`,
          ],
        ] as [string, ReactNode][])
      : []),
    ...(d.biflow
      ? ([
          [
            "Biflow",
            `The ${d.biflow} direction of a biflow record (RFC 5103), which Flowmon stores as two Flows. The fields below are the whole record's.`,
          ],
        ] as [string, ReactNode][])
      : []),
    ["Interfaces", `in ${d.ingressInterface || "–"}, out ${d.egressInterface || "–"}`],
    [
      "Exporter",
      <span key="e">
        <NamedExporter address={d.exporter} /> <span className="text-muted-foreground">(domain {d.observationDomain})</span>
      </span>,
    ],
  )
  return (
    <>
      <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
        {rows.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="min-w-0 break-words">{value}</dd>
          </div>
        ))}
      </dl>
      <FlowLogLines localHost={d.localHost} start={d.start} end={d.end} />
      <div className="flex flex-col gap-2">
        <h3 className="text-sm font-medium">Fields</h3>
        {d.fieldsError ? (
          <p className="text-sm text-destructive">The stored fields can't be read: {d.fieldsError}</p>
        ) : (
          <ResponsiveTable
            label="Fields"
            rows={d.fields}
            rowKey={(f, i) => `${f.enterprise ?? 0}/${f.id}/${i}`}
            columns={[
              {
                id: "element",
                header: "Element",
                cell: (f) => (
                  <div className="flex flex-col">
                    <span className="font-mono text-ident">{f.name}</span>
                    <span className="text-xs text-muted-foreground">
                      <FieldID f={f} />
                    </span>
                  </div>
                ),
                phone: { slot: "title", cell: (f) => <span className="font-mono text-ident">{f.name}</span> },
              },
              { id: "id", header: "Element ID", desktop: false, cell: (f) => <FieldID f={f} />, phone: "detail" },
              { id: "value", header: "Value", className: "max-w-56 whitespace-normal", cell: (f) => <FieldValue f={f} />, phone: "body" },
              {
                id: "raw",
                header: "Raw",
                className: "max-w-40 font-mono text-ident break-all whitespace-normal text-muted-foreground",
                cell: (f) => f.raw,
                phone: { slot: "body", cell: (f) => <span className="mt-1 block font-mono text-ident break-all text-muted-foreground">raw {f.raw}</span> },
              },
            ]}
          />
        )}
      </div>
    </>
  )
}

type Field = FlowDetail["fields"][number]

/** Which Information Element a field is: its enterprise, id and type. */
function FieldID({ f }: { f: Field }) {
  return (
    <>
      {f.enterprise ? `enterprise ${f.enterprise}, ` : ""}id {f.id}
      {f.type ? `, ${f.type}` : ""}
    </>
  )
}

/** A field's decoded value, marked when Flowmon doesn't know the element, with its decoding error. */
function FieldValue({ f }: { f: Field }) {
  return (
    <>
      <span className="font-mono text-ident break-all">{f.value}</span>
      {!f.known && (
        <Badge variant="outline" className="ml-2">
          raw
        </Badge>
      )}
      {f.error && <span className="block text-destructive">{f.error}</span>}
    </>
  )
}
