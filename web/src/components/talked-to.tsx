import type { UseQueryResult } from "@tanstack/react-query"
import { useSearchParams } from "react-router"

import { BytesInOut } from "@/components/bytes-in-out"
import { bytesColumns, type BytesColumn } from "@/components/bytes-table"
import { Link } from "@/components/link"
import { LocalHostName, NamedHost, NamedRemote, RemoteName } from "@/components/named"
import { ResponsiveTable, type Column as TableColumn } from "@/components/responsive-table"
import { useOpenRows } from "@/hooks/use-open-rows"
import { QueryError, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { ServicePort } from "@/components/service-port"
import { SharedAddressNote } from "@/components/shared-address-note"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { useCan } from "@/hooks/use-can"
import type { HostPeers, WithIncomplete } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { countedNote, formatNumber } from "@/lib/format"
import { serviceKey, useServiceNames } from "@/lib/services"
import { sortRows, useSort } from "@/lib/sort"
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
        <RefreshError what="who it talked to" query={peers} />
        {peers.isPending ? (
          <SectionSkeleton rows={5} />
        ) : peers.isLoadingError ? (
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
            <SharedAddressNote what="Remote IPs" addresses={peers.data?.sharedAddresses} />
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
      countedNote(result),
    )
  } else if (result.truncated) {
    notes.push(`Showing the busiest ${formatNumber(result.items.length)} rows; quieter ones are left out.`)
  }
  if (notes.length === 0) return null
  return <p className="text-xs text-muted-foreground">{notes.join(" ")}</p>
}

type Column = BytesColumn

function PeersTable({ host, result, by }: { host: string; result: HostPeers; by: GroupBy }) {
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
      columns={[
        ...(by === "peer" ? peerColumns(names, result.exact) : serviceColumns(names)),
        bytes.received,
        bytes.sent,
        bytes.total,
        {
          id: "pivots",
          header: null,
          th: { "aria-label": "Open in" },
          className: "whitespace-nowrap text-right",
          cell: (g) => <Pivots host={host} g={g} canLogs={canLogs} />,
          phone: "hidden",
        },
      ]}
      sort={{ by: sort, onSort }}
      open={(g) => opens(g.key, <PhonePivots host={host} g={g} canLogs={canLogs} />)}
    />
  )
}

type Names = ReturnType<typeof useServiceNames>

const bytes = bytesColumns((g: PeerGroup) => g)

/** A Peer per row; a phone shows its name, then where it is, what it used and the bytes each way. */
function peerColumns(names: Names, exact: boolean): TableColumn<PeerGroup, Column>[] {
  return [
    {
      id: "peer",
      header: "Peer",
      className: "max-w-64",
      cell: (g) => (g.kind === "local" ? <NamedHost address={g.peer ?? ""} addresses={g.rows[0]?.addresses} /> : <NamedRemote address={g.peer ?? ""} />),
      phone: "title",
    },
    {
      id: "services",
      header: exact ? "Services" : "Service",
      className: "max-w-72",
      cell: (g) => {
        const shown = g.rows.slice(0, SHOWN_SERVICES)
        return exact ? (
          <div className="flex flex-wrap items-baseline gap-x-3">
            {shown.map((r) => (
              <ServicePort
                key={`${r.protocol}/${r.servicePort}`}
                protocol={r.protocol}
                port={r.servicePort}
                name={names[serviceKey(r.protocol, r.servicePort)]}
              />
            ))}
            {g.rows.length > shown.length && <span className="text-muted-foreground">+ {g.rows.length - shown.length} more</span>}
          </div>
        ) : (
          <span className="text-muted-foreground">Any</span>
        )
      },
      phone: "hidden",
    },
    {
      id: "country",
      header: "Country",
      cell: (g) =>
        g.country ? (
          <span title={countryName(g.country)}>{g.country}</span>
        ) : (
          <span className="text-muted-foreground">{g.kind === "local" ? "Local" : "Unknown"}</span>
        ),
      phone: "hidden",
    },
    {
      id: "about",
      header: "Where, what and bytes",
      desktop: false,
      cell: (g) => {
        const first = g.rows[0]
        return (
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
        )
      },
      phone: "detail",
    },
  ]
}

/** A service per row; a phone shows the service, then its busiest Peer and the bytes each way. */
function serviceColumns(names: Names): TableColumn<PeerGroup, Column>[] {
  const service = (g: PeerGroup) => (
    <ServicePort protocol={g.protocol ?? 0} port={g.servicePort ?? 0} name={names[serviceKey(g.protocol ?? 0, g.servicePort ?? 0)]} />
  )
  return [
    { id: "service", header: "Service", className: "max-w-72", cell: service, phone: "title" },
    {
      id: "peers",
      header: "Peers",
      className: "max-w-64",
      cell: (g) => (
        <div className="flex min-w-0 items-center gap-2">
          {g.rows[0].kind === "local" ? <NamedHost address={g.rows[0].peer} tight /> : <NamedRemote address={g.rows[0].peer} tight />}
          {g.rows.length > 1 && <span className="shrink-0 text-muted-foreground">+ {g.rows.length - 1} more</span>}
        </div>
      ),
      phone: {
        slot: "detail",
        cell: (g) => (
          <span className="flex min-w-0 items-baseline gap-1.5">
            <span className="min-w-0 truncate">
              {g.rows[0].kind === "local" ? <LocalHostName address={g.rows[0].peer} /> : <RemoteName address={g.rows[0].peer} />}
            </span>
            {g.rows.length > 1 && <span className="shrink-0">+ {g.rows.length - 1}</span>}
            <span aria-hidden>·</span>
            <BytesInOut item={g} />
          </span>
        ),
      },
    },
  ]
}

/** An opened row on a phone: the Peer's own page, then Flows and Logs. */
function PhonePivots({ host, g, canLogs }: { host: string; g: PeerGroup; canLogs: boolean }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      {g.peer !== undefined &&
        (g.kind === "local" ? <NamedHost address={g.peer} tight /> : <NamedRemote address={g.peer} tight />)}
      <Pivots host={host} g={g} canLogs={canLogs} />
    </div>
  )
}

const pivotClass = "text-sm underline-offset-4 hover:underline"

/** Flows and Logs for a row, each opening the other page on that row only. */
function Pivots({ host, g, canLogs }: { host: string; g: PeerGroup; canLogs: boolean }) {
  const what = g.peer ?? `${g.servicePort}/${g.protocol}`
  const flows = g.peer === undefined || canFilterByPeer(g.peer)
  const logs = canLogs && g.peer !== undefined && !g.peer.includes("/")
  return (
    <span className="inline-flex items-center gap-3">
      {flows && (
        <Link to={flowsPivot(host, g)} aria-label={`Flows with ${what}`} className={pivotClass}>
          Flows
        </Link>
      )}
      {logs && (
        <Link to={logsPivot(host, g.peer!)} aria-label={`Logs mentioning ${what}`} className={pivotClass}>
          Logs
        </Link>
      )}
    </span>
  )
}
