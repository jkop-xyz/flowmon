import { useQuery } from "@tanstack/react-query"
import { AlertTriangle, RotateCw } from "lucide-react"
import { useState } from "react"
import { Link, useLocation, useParams } from "react-router"

import { EstimateNote } from "@/components/estimate"
import { SortableHead } from "@/components/sortable-head"
import { FlowDetailSheet, FlowTable } from "@/components/flow-table"
import { DetailTabs, type DetailTab } from "@/components/detail-tabs"
import { RemoteIPLogsCard } from "@/components/log-link-cards"
import { logCountLabel, useMentionLogCount } from "@/lib/log-counts"
import { BytesInOut } from "@/components/bytes-table"
import { LocalHostName, NamedHost } from "@/components/named"
import { ResponsiveTable } from "@/components/responsive-table"
import { useLocalNames } from "@/lib/names"
import { Page, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Stat, StatGrid } from "@/components/stat"
import { CoverageNote, DBIPNote } from "@/components/remote"
import { ReverseDNS } from "@/components/reverse-dns"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { fetchRDAP, fetchRemoteNames, fetchFlows, fetchRemoteIP, type Registration, type RemoteDetail } from "@/lib/api"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatBytes, formatDateTime, formatNumber } from "@/lib/format"
import { asnLabel, countryLabel } from "@/lib/geoip"
import { useReverseDNS } from "@/lib/reverse-dns"
import { localHostPath } from "@/lib/hosts"
import { bytesSortColumns, listSort, sortRows, useSort } from "@/lib/sort"
import { pivotSearch } from "@/lib/tabs"
import { usePageSubject } from "@/hooks/use-page-subject"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"

export function RemoteIPPage() {
  const { ip = "" } = useParams()
  usePageSubject(ip)
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const detail = useQuery({
    queryKey: ["remote-ip", ip, range.value, exporter],
    queryFn: ({ signal }) => fetchRemoteIP(ip, { ...resolveRange(range), exporter }, signal),
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
  const flows = useRemoteFlows(ip)
  const logs = useMentionLogCount(ip)
  const rangeFrom = resolveRange(range).from
  const d = detail.data?.result

  const tabs: DetailTab[] = []
  if (d) {
    tabs.push(
      {
        id: "activity",
        label: "Activity",
        content: (
          <>
            <RemoteStatsCard d={d} />
            <LookedUpAsCard ip={ip} />
            <RegistrationCard ip={ip} />
          </>
        ),
      },
      {
        id: "talked-to",
        label: "Talked to",
        count: formatNumber(d.localHosts.length),
        content: <LocalHostsCard d={d} rangeFrom={rangeFrom} label={range.phrase} />,
      },
    )
    if (logs) tabs.push({ id: "log-lines", label: "Log lines", count: logCountLabel(logs), content: <RemoteIPLogsCard ip={ip} /> })
    tabs.push({
      id: "flows",
      label: "Flows",
      count: flows.data ? formatNumber(flows.data.total) : undefined,
      content: <FlowsCard ip={ip} query={flows} />,
    })
  }

  return (
    <Page subject={ip} facts={detail.isSuccess && <RemoteFacts d={detail.data.result} />} refreshing={detail.isPlaceholderData}>
      {detail.isPending ? (
        <SectionSkeleton rows={4} />
      ) : detail.isError ? (
        <QueryError title={`Couldn't load ${ip}`} error={detail.error} />
      ) : (
        <DetailTabs label={`${ip}: sections`} tabs={tabs} />
      )}
    </Page>
  )
}

/** Under the address: its reverse DNS name, where it is, and a note when its stored Flows say otherwise. */
function RemoteFacts({ d }: { d: RemoteDetail }) {
  const names = useReverseDNS([d.remoteIp])
  const name = names[d.remoteIp]
  // Today's lookup comes first; stored Flows keep what was known when they arrived.
  const now = d.current ?? d
  const storedDiffers =
    d.current && (d.country || d.asn) && (d.country !== d.current.country || d.asn !== d.current.asn)
  return (
    <>
      {name?.status === "resolved" ? (
        <span className="font-mono text-ident text-foreground">{name.name}</span>
      ) : name?.status === "pending" || !name ? (
        <ReverseDNS name={name} className="h-4 w-40" />
      ) : (
        <span>{name.status === "failed" ? "Reverse DNS didn't answer; trying again later." : "No reverse DNS name."}</span>
      )}
      <span>
        {countryLabel(now.country)} · {asnLabel(now)}
      </span>
      {storedDiffers && (
        <span className="text-xs">
          Its Flows were stored as {countryLabel(d.country)} · {asnLabel(d)}; the GeoIP database has changed since.
        </span>
      )}
    </>
  )
}

function RemoteStatsCard({ d }: { d: RemoteDetail }) {
  return (
    <Card>
      <CardContent className="flex flex-col gap-4">
        <StatGrid>
          <Stat label="Received from it" value={formatBytes(d.receivedBytes)} />
          <Stat label="Sent to it" value={formatBytes(d.sentBytes)} />
          <Stat label="Flows" value={formatNumber(Math.round(d.flows))} />
          <Stat label="Local Hosts" value={d.localHosts.length} />
        </StatGrid>
        <EstimateNote estimated={d.estimatedBytes} total={d.receivedBytes + d.sentBytes} />
        <DBIPNote />
      </CardContent>
    </Card>
  )
}

type LocalHostColumn = "host" | "received" | "sent" | "total" | "flows"

function LocalHostsCard({ d, rangeFrom, label }: { d: RemoteDetail; rangeFrom: Date; label: string }) {
  const names = useLocalNames(d.localHosts.map((h) => h.host))
  const [sort, onSort] = useSort<LocalHostColumn>({ key: "total", asc: false }, ["host"])
  const value = (h: RemoteDetail["localHosts"][number]) =>
    ({ host: names[h.host]?.name ?? h.host, received: h.receivedBytes, sent: h.sentBytes, total: h.totalBytes, flows: h.flows })[
      sort.key
    ]
  const rows = sortRows(d.localHosts, value, sort.asc)
  const { search } = useLocation()
  const head = (column: LocalHostColumn, text: string, numeric = false) => (
    <SortableHead column={column} sort={sort} onSort={onSort} numeric={numeric}>
      {text}
    </SortableHead>
  )
  return (
    <Card>
      <CardHeader>
        <CardTitle>Local Hosts</CardTitle>
        <CardDescription>The Local Hosts that talked to {d.remoteIp}, {label}.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {d.localHosts.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Local Host talked to it in this time range.</p>
        ) : (
          <ResponsiveTable
            label="Local Hosts"
            rows={rows}
            rowKey={(h) => h.host}
            listRow={(h) => ({
              title: <LocalHostName address={h.host} />,
              value: formatBytes(h.totalBytes),
              detail: (
                <>
                  <BytesInOut item={h} /> · {formatNumber(Math.round(h.flows))} Flows
                </>
              ),
              to: localHostPath(h.host, names[h.host]?.device?.mac) + pivotSearch(search),
            })}
            sort={listSort(sort, onSort, { ...bytesSortColumns, flows: "Flows", host: "Local Host" })}
            head={
              <TableRow>
                {head("host", "Local Host")}
                {head("received", "Received", true)}
                {head("sent", "Sent", true)}
                {head("total", "Total", true)}
                {head("flows", "Flows", true)}
              </TableRow>
            }
          >
            {rows.map((h) => (
              <TableRow key={h.host}>
                <TableCell className="max-w-72">
                  <NamedHost address={h.host} exporterHost={h.localIsExporterHost} />
                </TableCell>
                <TableCell className="text-right tabular-nums">{formatBytes(h.receivedBytes)}</TableCell>
                <TableCell className="text-right tabular-nums">{formatBytes(h.sentBytes)}</TableCell>
                <TableCell className="text-right tabular-nums">{formatBytes(h.totalBytes)}</TableCell>
                <TableCell className="text-right tabular-nums">{formatNumber(Math.round(h.flows))}</TableCell>
              </TableRow>
            ))}
          </ResponsiveTable>
        )}
        <CoverageNote coverage={d} rangeFrom={rangeFrom} />
      </CardContent>
    </Card>
  )
}

function useRemoteFlows(ip: string) {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  return useQuery({
    queryKey: ["flows", "remote", ip, range.value, exporter],
    queryFn: ({ signal }) =>
      fetchFlows({ ...resolveRange(range), exporter }, { remote: ip }, { sort: "end", asc: false, limit: 100, offset: 0 }, signal),
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
}

function FlowsCard({ ip, query }: { ip: string; query: ReturnType<typeof useRemoteFlows> }) {
  const { range } = useTimeRange()
  const { search } = useLocation()
  const [selected, setSelected] = useState<string | null>(null)
  const rangeFrom = resolveRange(range).from
  const explorer = new URLSearchParams(search)
  explorer.set("remote", ip)
  const truncated = query.data?.rawFrom && new Date(query.data.rawFrom) > rangeFrom
  return (
    <Card refreshing={query.isPlaceholderData}>
      <CardHeader>
        <CardTitle>Flows</CardTitle>
        <CardDescription>Its raw Flows, newest first. Click one for every field.</CardDescription>
        <CardAction>
          <Link to={{ pathname: "/flows", search: explorer.toString() }} className="text-sm underline-offset-4 hover:underline">
            Open in Flow Explorer
          </Link>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {query.isPending ? (
          <SectionSkeleton rows={6} />
        ) : query.isError ? (
          <QueryError title="Couldn't load its Flows" error={query.error} />
        ) : query.data.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            {query.data.rawFrom ? "No raw Flows with it in this time range." : "No raw Flows are kept yet."}
          </p>
        ) : (
          <FlowTable items={query.data.items} hidden={["peer", "network"]} onSelect={(f) => setSelected(f.id)} />
        )}
        {query.data && (query.data.total > query.data.items.length || truncated) && (
          <p className="text-xs text-muted-foreground">
            {query.data.total > query.data.items.length &&
              `Showing the newest ${query.data.items.length} of ${formatNumber(query.data.total)}. `}
            {truncated &&
              `Raw Flows are only kept from ${formatDateTime(query.data.rawFrom!)}, so older Flows in this time range aren't available. The totals above still include them.`}
          </p>
        )}
      </CardContent>
      <FlowDetailSheet id={selected} onClose={() => setSelected(null)} />
    </Card>
  )
}

/** The names Local Hosts looked this address up as, from the DNS Data Sources. Shown only when there are any. */
function LookedUpAsCard({ ip }: { ip: string }) {
  const { search } = useLocation()
  const query = useQuery({
    queryKey: ["remote-names", ip],
    queryFn: ({ signal }) => fetchRemoteNames(ip, signal),
    refetchInterval: 60_000,
  })
  if (!query.data || query.data.names.length === 0) return null
  return (
    <Card>
      <CardHeader>
        <CardTitle>Looked up as</CardTitle>
        <CardDescription>
          The names whose DNS answers held {ip} in the last {query.data.days} days, most looked up first.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <ResponsiveTable
          label="Looked up as"
          rows={query.data.names}
          rowKey={(n) => n.name}
          listRow={(n) => ({
            title: <span className="font-mono text-ident">{n.name}</span>,
            value: formatNumber(n.lookups),
            detail: (
              <>
                {formatNumber(n.clients)} Local Hosts · last <TimeAgo iso={n.last} now={query.dataUpdatedAt} />
              </>
            ),
            to: `/dns/${encodeURIComponent(n.name)}` + pivotSearch(search),
          })}
          head={
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead className="text-right">Lookups</TableHead>
              <TableHead className="text-right">Local Hosts</TableHead>
              <TableHead>Last</TableHead>
            </TableRow>
          }
        >
          {query.data.names.map((n) => (
            <TableRow key={n.name}>
              <TableCell className="max-w-96 truncate" title={n.name}>
                <Link
                  to={{ pathname: `/dns/${encodeURIComponent(n.name)}`, search: pivotSearch(search) }}
                  className="font-mono text-ident underline-offset-4 hover:underline"
                >
                  {n.name}
                </Link>
              </TableCell>
              <TableCell className="text-right tabular-nums">{formatNumber(n.lookups)}</TableCell>
              <TableCell className="text-right tabular-nums">{formatNumber(n.clients)}</TableCell>
              <TableCell>
                <span title={formatDateTime(n.last)}>
                  <TimeAgo iso={n.last} now={query.dataUpdatedAt} />
                </span>
              </TableCell>
            </TableRow>
          ))}
        </ResponsiveTable>
      </CardContent>
    </Card>
  )
}

/** Registration details from the address's registry (RDAP), fetched when the page opens. */
function RegistrationCard({ ip }: { ip: string }) {
  const query = useQuery({
    queryKey: ["rdap", ip],
    queryFn: ({ signal }) => fetchRDAP(ip, signal),
    staleTime: 60 * 60_000,
    retry: false,
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>Registration</CardTitle>
        <CardDescription>Who holds the network {ip} belongs to, according to its regional registry (RDAP).</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {query.isPending ? (
          <SectionSkeleton rows={3} />
        ) : query.isError ? (
          <Alert variant="warning">
            <AlertTriangle />
            <AlertTitle>Couldn't get the registration</AlertTitle>
            <AlertDescription>
              <p>{query.error.message}</p>
              <Button size="sm" variant="outline" className="mt-2" onClick={() => void query.refetch()}>
                <RotateCw />
                Try again
              </Button>
            </AlertDescription>
          </Alert>
        ) : query.data.status === "not-found" || !query.data.registration ? (
          <p className="text-sm text-muted-foreground">The registry has no record of this address.</p>
        ) : (
          <RegistrationDetails r={query.data.registration} fetchedAt={query.data.fetchedAt} now={query.dataUpdatedAt} />
        )}
      </CardContent>
    </Card>
  )
}

function RegistrationDetails({ r, fetchedAt, now }: { r: Registration; fetchedAt: string; now: number }) {
  const rows: [string, React.ReactNode][] = []
  if (r.organisation) rows.push(["Holder", r.organisation])
  if (r.name || r.handle) rows.push(["Network", [r.name, r.handle && r.handle !== r.name ? `(${r.handle})` : ""].filter(Boolean).join(" ")])
  if (r.cidrs.length > 0) rows.push(["CIDR", <span key="cidr" className="font-mono text-ident">{r.cidrs.join(", ")}</span>])
  if (r.start && r.end) rows.push(["Range", <span key="range" className="font-mono text-ident">{`${r.start} – ${r.end}`}</span>])
  if (r.type) rows.push(["Type", r.type])
  if (r.country) rows.push(["Country", countryLabel(r.country)])
  if (r.abuseEmail)
    rows.push([
      "Abuse contact",
      <a key="abuse" href={`mailto:${r.abuseEmail}`} className="underline underline-offset-4">
        {r.abuseEmail}
      </a>,
    ])
  if (r.registered) rows.push(["Registered", formatDateTime(r.registered)])
  if (r.lastChanged) rows.push(["Last changed", formatDateTime(r.lastChanged)])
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
      <p className="text-xs text-muted-foreground">
        From {r.server ?? "the registry"}, fetched <TimeAgo iso={fetchedAt} now={now} />. Kept for a week.
      </p>
    </>
  )
}
