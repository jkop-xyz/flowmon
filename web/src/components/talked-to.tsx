import type { UseQueryResult } from "@tanstack/react-query"
import { Link, useLocation, useSearchParams } from "react-router"

import { BytesCells, BytesHeads, BytesInOut, type BytesColumn } from "@/components/bytes-table"
import { LocalHostName, NamedHost, NamedRemote, RemoteName } from "@/components/named"
import { ResponsiveTable, type ListRow } from "@/components/responsive-table"
import { useOpenRows } from "@/hooks/use-open-rows"
import { QueryError, SectionSkeleton } from "@/components/page"
import { ServicePort } from "@/components/service-port"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { useCan } from "@/hooks/use-can"
import type { HostPeers, WithIncomplete } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { formatBytes, formatNumber } from "@/lib/format"
import { serviceKey, useServiceNames } from "@/lib/services"
import { sortRows, useSort, listSort, bytesSortColumns } from "@/lib/sort"
import {
  canFilterByPeer,
  flowsPivot,
  groupPeers,
  logsPivot,
  type GroupBy,
  type PeerGroup,
} from "@/lib/talked-to"
import { useTimeRange } from "@/lib/time-range"

/** How many services a Peer's row names before "+ n more". */
const SHOWN_SERVICES = 2

const choices: { value: GroupBy; label: string }[] = [
  { value: "peer", label: "Peer" },
  { value: "service", label: "Service" },
]

/**
 * Who a Local Host or Device talked to, as one table: each Peer with the services it used, its
 * country and the bytes, or each service with the Peers behind it (Group by, kept in `?by=`). A
 * row's Flows opens the Flow Explorer on exactly that Peer (or service) for this host; its Logs
 * opens the lines from the host that mention the Peer.
 */
export function TalkedToCard({ host, peers }: { host: string; peers: UseQueryResult<WithIncomplete<HostPeers>> }) {
  const label = useTimeRange().range.phrase
  const [params, setParams] = useSearchParams()
  const result = peers.data?.result
  // Rows from the summaries have no service to group by.
  const by: GroupBy = result?.exact === false || params.get("by") !== "service" ? "peer" : "service"
  const setBy = (next: GroupBy) =>
    setParams(
      (prev) => {
        const updated = new URLSearchParams(prev)
        if (next === "peer") updated.delete("by")
        else updated.set("by", next)
        return updated
      },
      { replace: true },
    )
  return (
    <Card refreshing={peers.isPlaceholderData}>
      <CardHeader>
        <CardTitle>Talked to</CardTitle>
        <CardDescription>Who it exchanged traffic with, {label}: Remote IPs and other Local Hosts.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {peers.isPending ? (
          <SectionSkeleton rows={5} />
        ) : peers.isError ? (
          <QueryError title="Couldn't load who it talked to" error={peers.error} />
        ) : result!.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">No traffic with other hosts in this time range.</p>
        ) : (
          <>
            <div className="flex items-center gap-2">
              <Label htmlFor="talked-to-by">Group by</Label>
              <Select value={by} onValueChange={(v) => setBy(v as GroupBy)} disabled={!result!.exact}>
                <SelectTrigger id="talked-to-by" size="sm" className="w-32">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {choices.map((c) => (
                    <SelectItem key={c.value} value={c.value}>
                      {c.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <PeersTable host={host} result={result!} by={by} />
            <TalkedToNote result={result!} />
          </>
        )}
      </CardContent>
    </Card>
  )
}

/** Says what the table can't show: that a long range has no services, and that it keeps the busiest rows. */
function TalkedToNote({ result }: { result: HostPeers }) {
  const notes: string[] = []
  if (!result.exact) {
    notes.push(
      result.reason === "retention"
        ? "Approximate: Flowmon no longer keeps the raw Flows from that far back, so these rows come from summaries without services."
        : "Approximate: this range is longer than a day, so these rows come from summaries without services. Choose 24 hours or less for services.",
    )
  } else if (result.truncated) {
    notes.push(`Showing the busiest ${formatNumber(result.items.length)} rows; quieter ones are left out.`)
  }
  if (notes.length === 0) return null
  return <p className="text-xs text-muted-foreground">{notes.join(" ")}</p>
}

type Column = BytesColumn

function PeersTable({ host, result, by }: { host: string; result: HostPeers; by: GroupBy }) {
  const { search } = useLocation()
  const canLogs = useCan("logs:read")
  const [sort, onSort] = useSort<Column>({ key: "total", asc: false })
  const opens = useOpenRows()
  const groups = sortRows(
    groupPeers(result.items, by),
    (g) => (sort.key === "received" ? g.receivedBytes : sort.key === "sent" ? g.sentBytes : g.totalBytes),
    sort.asc,
  )
  const names = useServiceNames(
    result.exact ? result.items.map((r) => ({ protocol: r.protocol, port: r.servicePort })) : [],
  )
  return (
    <ResponsiveTable
      label={by === "peer" ? "Peers" : "Services"}
      rows={groups}
      rowKey={(g) => g.key}
      listRow={(g) => ({
        ...(by === "peer" ? peerLine(g, names, result.exact) : serviceLine(g, names)),
        value: formatBytes(g.totalBytes),
        ...opens(g.key, <PhonePivots host={host} g={g} search={search} canLogs={canLogs} />),
      })}
      sort={listSort(sort, onSort, bytesSortColumns)}
      head={
        by === "peer" ? (
          <TableRow>
            <TableHead>Peer</TableHead>
            <TableHead>{result.exact ? "Services" : "Service"}</TableHead>
            <TableHead>Country</TableHead>
            <BytesHeads sort={sort} onSort={onSort} />
            <TableHead aria-label="Open in" />
          </TableRow>
        ) : (
          <TableRow>
            <TableHead>Service</TableHead>
            <TableHead>Peers</TableHead>
            <BytesHeads sort={sort} onSort={onSort} />
            <TableHead aria-label="Open in" />
          </TableRow>
        )
      }
    >
      {groups.map((g) => (
        <TableRow key={g.key}>
          {by === "peer" ? (
            <PeerCells g={g} names={names} exact={result.exact} />
          ) : (
            <ServiceCells g={g} names={names} />
          )}
          <BytesCells item={g} />
          <TableCell className="whitespace-nowrap text-right">
            <Pivots host={host} g={g} search={search} canLogs={canLogs} />
          </TableCell>
        </TableRow>
      ))}
    </ResponsiveTable>
  )
}

type Names = ReturnType<typeof useServiceNames>

function PeerCells({ g, names, exact }: { g: PeerGroup; names: Names; exact: boolean }) {
  const peer = g.peer ?? ""
  const shown = g.rows.slice(0, SHOWN_SERVICES)
  return (
    <>
      <TableCell className="max-w-64">
        {g.kind === "local" ? (
          <NamedHost address={peer} addresses={g.rows[0]?.addresses} />
        ) : (
          <NamedRemote address={peer} />
        )}
      </TableCell>
      <TableCell className="max-w-72">
        {exact ? (
          <div className="flex flex-wrap items-baseline gap-x-3">
            {shown.map((r) => (
              <ServicePort
                key={`${r.protocol}/${r.servicePort}`}
                protocol={r.protocol}
                port={r.servicePort}
                name={names[serviceKey(r.protocol, r.servicePort)]}
              />
            ))}
            {g.rows.length > shown.length && (
              <span className="text-muted-foreground">+ {g.rows.length - shown.length} more</span>
            )}
          </div>
        ) : (
          <span className="text-muted-foreground">Any</span>
        )}
      </TableCell>
      <TableCell>
        {g.country ? (
          <span title={countryName(g.country)}>{g.country}</span>
        ) : (
          <span className="text-muted-foreground">{g.kind === "local" ? "Local" : "Unknown"}</span>
        )}
      </TableCell>
    </>
  )
}

function ServiceCells({ g, names }: { g: PeerGroup; names: Names }) {
  const top = g.rows[0]
  return (
    <>
      <TableCell className="max-w-72">
        <ServicePort
          protocol={g.protocol ?? 0}
          port={g.servicePort ?? 0}
          name={names[serviceKey(g.protocol ?? 0, g.servicePort ?? 0)]}
        />
      </TableCell>
      <TableCell className="max-w-64">
        <div className="flex min-w-0 items-center gap-2">
          {top.kind === "local" ? (
            <NamedHost address={top.peer} tight />
          ) : (
            <NamedRemote address={top.peer} tight />
          )}
          {g.rows.length > 1 && <span className="shrink-0 text-muted-foreground">+ {g.rows.length - 1} more</span>}
        </div>
      </TableCell>
    </>
  )
}

/** A Peer on a phone: its name, then where it is, what it used and the bytes each way. */
function peerLine(g: PeerGroup, names: Names, exact: boolean): Pick<ListRow, "title" | "detail"> {
  const peer = g.peer ?? ""
  const first = g.rows[0]
  return {
    title: g.kind === "local" ? <LocalHostName address={peer} /> : <RemoteName address={peer} />,
    detail: (
      <span className="flex min-w-0 items-baseline gap-1.5">
        <span className="shrink-0">{g.country ?? (g.kind === "local" ? "Local" : "Unknown")}</span>
        {exact && first && (
          <>
            <span aria-hidden>·</span>
            <ServicePort protocol={first.protocol} port={first.servicePort} name={names[serviceKey(first.protocol, first.servicePort)]} />
            {g.rows.length > 1 && <span className="shrink-0">+ {g.rows.length - 1}</span>}
          </>
        )}
        <span aria-hidden>·</span>
        <BytesInOut item={g} />
      </span>
    ),
  }
}

/** A service on a phone: the service, then its busiest Peer and the bytes each way. */
function serviceLine(g: PeerGroup, names: Names): Pick<ListRow, "title" | "detail"> {
  const top = g.rows[0]
  return {
    title: <ServicePort protocol={g.protocol ?? 0} port={g.servicePort ?? 0} name={names[serviceKey(g.protocol ?? 0, g.servicePort ?? 0)]} />,
    detail: (
      <span className="flex min-w-0 items-baseline gap-1.5">
        <span className="min-w-0 truncate">
          {top.kind === "local" ? <LocalHostName address={top.peer} /> : <RemoteName address={top.peer} />}
        </span>
        {g.rows.length > 1 && <span className="shrink-0">+ {g.rows.length - 1}</span>}
        <span aria-hidden>·</span>
        <BytesInOut item={g} />
      </span>
    ),
  }
}

/** An opened row on a phone: the Peer's own page, then Flows and Logs. */
function PhonePivots({ host, g, search, canLogs }: { host: string; g: PeerGroup; search: string; canLogs: boolean }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      {g.peer !== undefined &&
        (g.kind === "local" ? <NamedHost address={g.peer} tight /> : <NamedRemote address={g.peer} tight />)}
      <Pivots host={host} g={g} search={search} canLogs={canLogs} />
    </div>
  )
}

const pivotClass = "text-sm underline-offset-4 hover:underline"

/** Flows and Logs for a row, each opening the other page on that row only. */
function Pivots({ host, g, search, canLogs }: { host: string; g: PeerGroup; search: string; canLogs: boolean }) {
  const what = g.peer ?? `${g.servicePort}/${g.protocol}`
  const flows = g.peer === undefined || canFilterByPeer(g.peer)
  const logs = canLogs && g.peer !== undefined && !g.peer.includes("/")
  return (
    <span className="inline-flex items-center gap-3">
      {flows && (
        <Link to={flowsPivot(host, g, search)} aria-label={`Flows with ${what}`} className={pivotClass}>
          Flows
        </Link>
      )}
      {logs && (
        <Link to={logsPivot(host, g.peer!, search)} aria-label={`Logs mentioning ${what}`} className={pivotClass}>
          Logs
        </Link>
      )}
    </span>
  )
}
