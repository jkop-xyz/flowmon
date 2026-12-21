import { useQuery } from "@tanstack/react-query"
import { Search } from "lucide-react"
import { useState, type FormEvent } from "react"
import { useNavigate, useLocation } from "react-router"

import { EstimateMark, EstimateNote } from "@/components/estimate"
import { SortableHead } from "@/components/sortable-head"
import { Page, QueryError, Section, SectionSkeleton } from "@/components/page"
import { NamedRemote, RemoteName } from "@/components/named"
import { ResponsiveTable } from "@/components/responsive-table"
import { CoverageNote, DBIPNote } from "@/components/remote"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { TableCell, TableRow } from "@/components/ui/table"
import { fetchRemoteIPs, type RemoteSort } from "@/lib/api"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatBytes, formatNumber } from "@/lib/format"
import { asnLabel, countryLabel } from "@/lib/geoip"
import { listSort, sortRows, useSort } from "@/lib/sort"
import { pivotSearch } from "@/lib/tabs"
import { cn } from "@/lib/utils"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"

/** Accepts an address and opens its page. */
function OpenIPForm() {
  const navigate = useNavigate()
  const { search } = useLocation()
  const [value, setValue] = useState("")
  const [error, setError] = useState("")
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const ip = value.trim()
    // The server checks properly; this only catches obvious typos.
    if (!/^[0-9a-fA-F:.]+$/.test(ip) || !(ip.includes(".") || ip.includes(":"))) {
      setError("Enter an IPv4 or IPv6 address.")
      return
    }
    setError("")
    navigate({ pathname: `/remote/${ip}`, search })
  }
  return (
    <form noValidate onSubmit={submit} className="flex flex-col gap-1">
      <div className="flex gap-2">
        <Input
          value={value}
          onChange={(e) => setValue(e.target.value)}
          placeholder="Open an address, e.g. 1.1.1.1"
          aria-label="IP address"
          className="h-8 w-full sm:w-64"
        />
        <Button type="submit" size="sm" variant="outline">
          <Search />
          Open
        </Button>
      </div>
      {error && <p className="text-sm text-destructive">{error}</p>}
    </form>
  )
}

type RemoteColumn = "ip" | "country" | "asn" | RemoteSort

/** Received and Sent make way below `lg`, where Total holds both and the table would scroll sideways. */
const wideOnly = "hidden lg:table-cell"
const remoteTextColumns = ["ip", "country", "asn"] as const

export function RemoteIPsPage() {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const [sort, onSort] = useSort<RemoteColumn>({ key: "total", asc: false }, remoteTextColumns)
  // Number columns rank on the server, so the list is the top by that column; text
  // columns sort the listed Remote IPs.
  const text = (remoteTextColumns as readonly string[]).includes(sort.key)
  const server = text ? { by: "total" as RemoteSort, asc: false } : { by: sort.key as RemoteSort, asc: sort.asc }
  const query = useQuery({
    queryKey: ["remote-ips", range.value, exporter, server.by, server.asc],
    queryFn: ({ signal }) => fetchRemoteIPs({ ...resolveRange(range), exporter }, server.by, server.asc, signal),
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
  const rangeFrom = resolveRange(range).from
  const fetched = query.data?.result.items ?? []
  const items = !text
    ? fetched
    : sortRows(
        fetched,
        (it) => (sort.key === "ip" ? it.remoteIp : sort.key === "country" ? countryLabel(it.country) : asnLabel(it)),
        sort.asc,
      )
  const { search } = useLocation()
  const head = (column: RemoteColumn, label: string, numeric = false, className?: string) => (
    <SortableHead column={column} sort={sort} onSort={onSort} numeric={numeric} className={className}>
      {label}
    </SortableHead>
  )

  return (
    <Page refreshing={query.isPlaceholderData}>
      <Section
        description={<>The busiest addresses on the internet side, {range.phrase}.</>}
        action={<OpenIPForm />}
        className="gap-4"
      >
        {query.isPending ? (
          <SectionSkeleton rows={8} />
        ) : query.isError ? (
          <QueryError title="Couldn't load Remote IPs" error={query.error} />
        ) : query.data.result.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Flows with Remote IPs in this time range yet.</p>
        ) : (
          <ResponsiveTable
            label="Remote IPs"
            rows={items}
            rowKey={(it) => it.remoteIp}
            listRow={(it) => ({
              title: <RemoteName address={it.remoteIp} />,
              value: (
                <>
                  <span>
                    {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(it.totalBytes)}
                  </span>
                  <span className="text-xs text-muted-foreground">{formatNumber(Math.round(it.flows))} Flows</span>
                </>
              ),
              detail: [countryLabel(it.country), asnLabel(it)].filter(Boolean).join(" · "),
              to: `/remote/${it.remoteIp}` + pivotSearch(search),
            })}
            sort={listSort(sort, onSort, {
              total: "Total",
              received: "Received",
              sent: "Sent",
              flows: "Flows",
              hosts: "Local Hosts",
              ip: "Remote IP",
              country: "Country",
              asn: "ASN Owner",
            })}
            head={
              <TableRow>
                {head("ip", "Remote IP")}
                {head("country", "Country")}
                {head("asn", "ASN Owner")}
                {head("received", "Received", true, wideOnly)}
                {head("sent", "Sent", true, wideOnly)}
                {head("total", "Total", true)}
                {head("flows", "Flows", true)}
                {head("hosts", "Local Hosts", true)}
              </TableRow>
            }
          >
            {items.map((it) => (
              <TableRow key={it.remoteIp}>
                <TableCell className="max-w-56">
                  <NamedRemote address={it.remoteIp} />
                </TableCell>
                <TableCell>{countryLabel(it.country)}</TableCell>
                <TableCell className="max-w-52 truncate" title={asnLabel(it)}>
                  {asnLabel(it)}
                </TableCell>
                <TableCell className={cn("text-right tabular-nums", wideOnly)}>
                  {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(it.receivedBytes)}
                </TableCell>
                <TableCell className={cn("text-right tabular-nums", wideOnly)}>
                  {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(it.sentBytes)}
                </TableCell>
                <TableCell className="text-right tabular-nums">
                  {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(it.totalBytes)}
                </TableCell>
                <TableCell className="text-right tabular-nums">{formatNumber(Math.round(it.flows))}</TableCell>
                <TableCell className="text-right tabular-nums">{it.localHosts}</TableCell>
              </TableRow>
            ))}
          </ResponsiveTable>
        )}
        {query.data && (
          <>
            {query.data.result.otherBytes > 0 && (
              <p className="text-xs text-muted-foreground">
                {formatBytes(query.data.result.otherBytes)} of {formatBytes(query.data.result.totalBytes)} was with Remote
                IPs outside the lists.
              </p>
            )}
            <p className="text-xs text-muted-foreground">
              The list is the top 100 by the number column it is sorted by. Remote IP, Country and ASN Owner sort the
              listed ones.
            </p>
            <EstimateNote estimated={query.data.result.estimatedBytes} total={query.data.result.totalBytes} />
            <CoverageNote coverage={query.data.result} rangeFrom={rangeFrom} />
          </>
        )}
        <DBIPNote />
      </Section>
    </Page>
  )
}
