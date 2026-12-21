import { useQuery, type UseQueryResult } from "@tanstack/react-query"
import { type ReactNode } from "react"
import { Link, useLocation } from "react-router"

import { BarList, BarRow } from "@/components/bar-list"
import { BytesCells, BytesHeads, BytesInOut, type BytesColumn } from "@/components/bytes-table"
import { DomainsCard } from "@/components/domains-card"
import { LocalHostName, NamedHost, PlainAddress } from "@/components/named"
import { ResponsiveTable } from "@/components/responsive-table"
import { QueryError, SectionSkeleton } from "@/components/page"
import { Stat, StatGrid } from "@/components/stat"
import { ServicePort } from "@/components/service-port"
import { EstimateNote } from "@/components/estimate"
import { SortableHead } from "@/components/sortable-head"
import { TrafficChart, type TrafficSeries } from "@/components/traffic-chart"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"
import { TableCell, TableRow } from "@/components/ui/table"
import { fetchHostTraffic, type HostItem, type HostSummary, type WithIncomplete } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { useExporterFilter } from "@/lib/exporter-filter"
import { bytesOf, formatBytes, formatNumber } from "@/lib/format"
import { serviceKey, useServiceNames } from "@/lib/services"
import { hostPath } from "@/lib/hosts"
import { sortRows, useSort, listSort, bytesSortColumns } from "@/lib/sort"
import { pivotSearch } from "@/lib/tabs"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"

const trafficSeries: TrafficSeries<"receivedBps" | "sentBps">[] = [
  { key: "receivedBps", label: "Received", color: "var(--chart-1)" },
  { key: "sentBps", label: "Sent", color: "var(--chart-2)" },
]

/**
 * What a Local Host, or a Device, did: its traffic, then its addresses, domains, ports and where its
 * Remote IPs are.
 */
export function HostActivity({ host, summary, identity }: { host: string; summary: UseQueryResult<WithIncomplete<HostSummary>>; identity?: ReactNode }) {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const traffic = useQuery({
    queryKey: ["host-traffic", host, range.value, exporter],
    queryFn: ({ signal }) => fetchHostTraffic(host, { ...resolveRange(range), exporter }, signal),
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
  const serviceNames = useServiceNames(
    (summary.data?.result.ports ?? []).map((p) => ({ protocol: p.protocol ?? 0, port: p.servicePort ?? 0 })),
  )

  return (
    <>
      <Card refreshing={summary.isPlaceholderData || traffic.isPlaceholderData}>
        <CardHeader>
          <CardTitle>Traffic</CardTitle>
          <CardDescription>What it received and sent, {range.phrase}.</CardDescription>
          <CardAction>
            <ExplorerLink host={host} />
          </CardAction>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {summary.isPending ? (
            <SectionSkeleton rows={1} />
          ) : summary.isError ? (
            <QueryError title={`Couldn't load ${host}`} error={summary.error} />
          ) : (
            <StatGrid className="sm:grid-cols-5">
              <Stat label="Received" value={formatBytes(summary.data.result.receivedBytes)} />
              <Stat label="Sent" value={formatBytes(summary.data.result.sentBytes)} />
              <Stat label="With Remote IPs" value={formatBytes(summary.data.result.remoteBytes)} />
              <Stat label="Internal" value={formatBytes(summary.data.result.internalBytes)} />
              <Stat label="Flows" value={formatNumber(Math.round(summary.data.result.flows))} />
            </StatGrid>
          )}
          {traffic.isPending ? (
            <Skeleton className="h-72 w-full" />
          ) : traffic.isError ? (
            <QueryError title="Couldn't load its traffic" error={traffic.error} />
          ) : (
            <TrafficChart
              points={traffic.data.result.points}
              series={trafficSeries}
              stepSeconds={traffic.data.result.stepSeconds}
              rangeMs={range.ms}
              incompleteFrom={new Date(traffic.data.incompleteFrom).getTime()}
              selectable={{ subject: { kind: "host", host } }}
            />
          )}
          {summary.data && (
            <EstimateNote
              estimated={summary.data.result.estimatedBytes}
              total={summary.data.result.receivedBytes + summary.data.result.sentBytes}
            />
          )}
        </CardContent>
      </Card>
      {identity}
      {summary.data && (host.includes("/") || host.startsWith("device:")) && (
        <AddressesCard addresses={summary.data.result.addresses} />
      )}
      <div className="grid items-start gap-6 lg:grid-cols-2 3xl:grid-cols-4">
        <DomainsCard host={host} />
        <BarCard
          title="Service Ports"
          description="The services it used or offered."
          query={summary}
          items={summary.data?.result.ports}
          empty="No Flows in this time range."
          label={(it) => (
            <ServicePort
              protocol={it.protocol ?? 0}
              port={it.servicePort ?? 0}
              name={serviceNames[serviceKey(it.protocol ?? 0, it.servicePort ?? 0)]}
            />
          )}
          rowKey={(it) => `${it.protocol}/${it.servicePort}`}
        />
        <BarCard
          title="ASN Owners"
          description="Who announces the Remote IPs it talked to."
          query={summary}
          items={summary.data?.result.asns}
          empty="No traffic with Remote IPs in this time range."
          label={(it) => {
            const text = it.asn ? `AS${it.asn}${it.asnOrg ? ` ${it.asnOrg}` : ""}` : "Unknown"
            return (
              <span className="truncate" title={text}>
                {text}
              </span>
            )
          }}
          rowKey={(it) => String(it.asn ?? 0)}
        />
        <BarCard
          title="Countries"
          description="Where the Remote IPs it talked to are."
          query={summary}
          items={summary.data?.result.countries}
          empty="No traffic with Remote IPs in this time range."
          label={(it) => <span className="truncate">{it.country ? `${countryName(it.country)} (${it.country})` : "Unknown"}</span>}
          rowKey={(it) => it.country ?? ""}
        />
      </div>
    </>
  )
}

/** Opens the Flow Explorer filtered to this Local Host or Device, keeping the time range. */
function ExplorerLink({ host }: { host: string }) {
  const { search } = useLocation()
  const params = new URLSearchParams(search)
  if (host.startsWith("device:")) params.set("device", host.slice("device:".length))
  else params.set("host", host)
  return (
    <Link to={{ pathname: "/flows", search: params.toString() }} className="text-sm underline-offset-4 hover:underline">
      Open in Flow Explorer
    </Link>
  )
}

function AddressesCard({ addresses }: { addresses: { address: string; receivedBytes: number; sentBytes: number; totalBytes: number }[] }) {
  const [sort, onSort] = useSort<"address" | BytesColumn>({ key: "total", asc: false }, ["address"])
  const { search } = useLocation()
  const rows = sortRows(addresses, (a) => (sort.key === "address" ? a.address : bytesOf(a, sort.key)), sort.asc)
  return (
    <Card>
      <CardHeader>
        <CardTitle>Addresses</CardTitle>
        <CardDescription>The addresses that had traffic in this time range, counted together.</CardDescription>
      </CardHeader>
      <CardContent>
        {addresses.length === 0 ? (
          <p className="text-sm text-muted-foreground">No address had traffic in this time range.</p>
        ) : (
          <ResponsiveTable
            label="Addresses"
            rows={rows}
            rowKey={(a) => a.address}
            listRow={(a) => ({
              title: <LocalHostName address={a.address} device={null} dnsOnly />,
              value: formatBytes(a.totalBytes),
              detail: (
                <>
                  <PlainAddress value={a.address} /> · <BytesInOut item={a} />
                </>
              ),
              to: hostPath(a.address) + pivotSearch(search),
            })}
            sort={listSort(sort, onSort, { address: "Address", ...bytesSortColumns })}
            head={
              <TableRow>
                <SortableHead column="address" sort={sort} onSort={onSort}>
                  Address
                </SortableHead>
                <BytesHeads sort={sort} onSort={onSort} />
              </TableRow>
            }
          >
            {rows.map((a) => (
              <TableRow key={a.address}>
                <TableCell>
                  {/* The prefix's label names every address in it; reverse DNS may know more. No link back to a Device's own page. */}
                  <NamedHost address={a.address} device={null} dnsOnly />
                </TableCell>
                <BytesCells item={a} />
              </TableRow>
            ))}
          </ResponsiveTable>
        )}
      </CardContent>
    </Card>
  )
}

type SummaryQuery = { isPending: boolean; isError: boolean; error: Error | null }

/** A ranked list from the Local Host's summary, as bars split into received and sent. */
function BarCard({
  title,
  description,
  query,
  items,
  empty,
  label,
  rowKey,
}: {
  title: string
  description: string
  query: SummaryQuery
  items?: HostItem[]
  empty: string
  label: (item: HostItem) => ReactNode
  rowKey: (item: HostItem) => string
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
        <CardDescription>{description}</CardDescription>
      </CardHeader>
      <CardContent>
        {query.isPending ? (
          <SectionSkeleton rows={4} />
        ) : query.isError ? (
          <QueryError title={`Couldn't load ${title}`} error={query.error!} />
        ) : !items || items.length === 0 ? (
          <p className="text-sm text-muted-foreground">{empty}</p>
        ) : (
          <BarList>
            {items.map((it) => (
              <BarRow
                key={rowKey(it)}
                label={label(it)}
                total={it.totalBytes}
                received={it.receivedBytes}
                sent={it.sentBytes}
                max={items[0].totalBytes}
                estimated={it.estimatedBytes}
              />
            ))}
          </BarList>
        )}
      </CardContent>
    </Card>
  )
}
