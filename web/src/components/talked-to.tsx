import type { UseQueryResult } from "@tanstack/react-query"
import { Link, useLocation, useSearchParams } from "react-router"

import { BytesCells, BytesHeads, DataTable, type BytesColumn } from "@/components/bytes-table"
import { NamedHost, NamedRemote } from "@/components/named"
import { QueryError, SectionSkeleton } from "@/components/page"
import { ServicePort } from "@/components/service-port"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { useCan } from "@/hooks/use-can"
import type { HostPeers, WithIncomplete } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { formatNumber } from "@/lib/format"
import { serviceKey, useServiceNames } from "@/lib/services"
import { sortRows, useSort } from "@/lib/sort"
import {
  canFilterByPeer,
  flowsPivot,
  groupPeers,
  logsPivot,
  pivotSearch,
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
      "Approximate: this range is longer than a day, so these are the busiest Remote IPs and Local Peers from Flowmon's summaries, without their services. Choose 24 hours or less to see services and exact bytes.",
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
  const groups = sortRows(
    groupPeers(result.items, by),
    (g) => (sort.key === "received" ? g.receivedBytes : sort.key === "sent" ? g.sentBytes : g.totalBytes),
    sort.asc,
  )
  const names = useServiceNames(
    result.exact ? result.items.map((r) => ({ protocol: r.protocol, port: r.servicePort })) : [],
  )
  return (
    <DataTable
      head={
        by === "peer" ? (
          <>
            <TableHead>Name</TableHead>
            <TableHead>Address</TableHead>
            <TableHead>{result.exact ? "Services" : "Service"}</TableHead>
            <TableHead>Country</TableHead>
            <BytesHeads sort={sort} onSort={onSort} />
            <TableHead aria-label="Open in" />
          </>
        ) : (
          <>
            <TableHead>Service</TableHead>
            <TableHead>Peers</TableHead>
            <BytesHeads sort={sort} onSort={onSort} />
            <TableHead aria-label="Open in" />
          </>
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
    </DataTable>
  )
}

type Names = ReturnType<typeof useServiceNames>

function PeerCells({ g, names, exact }: { g: PeerGroup; names: Names; exact: boolean }) {
  const { search } = useLocation()
  const link = pivotSearch(search)
  const peer = g.peer ?? ""
  const shown = g.rows.slice(0, SHOWN_SERVICES)
  return (
    <>
      <TableCell className="max-w-64">
        {g.kind === "local" ? (
          <NamedHost address={peer} addresses={g.rows[0]?.addresses} tight search={link} />
        ) : (
          <NamedRemote address={peer} tight search={link} />
        )}
      </TableCell>
      <TableCell className="font-mono text-ident">{peer}</TableCell>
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
  const { search } = useLocation()
  const link = pivotSearch(search)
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
            <NamedHost address={top.peer} tight search={link} />
          ) : (
            <NamedRemote address={top.peer} tight search={link} />
          )}
          {g.rows.length > 1 && <span className="shrink-0 text-muted-foreground">+ {g.rows.length - 1} more</span>}
        </div>
      </TableCell>
    </>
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
