import { useQuery } from "@tanstack/react-query"
import { Search } from "lucide-react"
import { useState, type FormEvent } from "react"
import { useNavigate, useLocation } from "react-router"

import { EstimateMark, EstimateNote } from "@/components/estimate"
import { FieldError, Page, QueryError, Section, SectionSkeleton } from "@/components/page"
import { invalid } from "@/lib/field-errors"
import { NamedRemote } from "@/components/named"
import { ResponsiveTable } from "@/components/responsive-table"
import { CoverageNote, DBIPNote } from "@/components/remote"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { fetchRemoteIPs, type RemoteSort } from "@/lib/api"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatBytes, formatNumber } from "@/lib/format"
import { asnLabel, countryLabel } from "@/lib/geoip"
import { sortRows, useSort } from "@/lib/sort"
import { pivotSearch } from "@/lib/tabs"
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
          id="open-ip"
          {...invalid("open-ip", error)}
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
      <FieldError id="open-ip" error={error} />
    </form>
  )
}

type RemoteColumn = "ip" | "country" | "asn" | RemoteSort

/** Received and Sent make way below `lg`, where Total holds both and the table would scroll sideways. */
const wideOnly = "hidden lg:table-cell"

/** Bytes, marked when they are an estimate. */
const estimated = (it: { estimatedBytes?: number }, bytes: number) => (
  <>
    {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(bytes)}
  </>
)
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
            columns={[
              { id: "ip", header: "Remote IP", sort: "ip", className: "max-w-56", cell: (it) => <NamedRemote address={it.remoteIp} />, phone: "title" },
              { id: "country", header: "Country", sort: "country", cell: (it) => countryLabel(it.country), phone: "detail" },
              { id: "asn", header: "ASN Owner", sort: "asn", className: "max-w-52 truncate", td: (it) => ({ title: asnLabel(it) }), cell: (it) => asnLabel(it), phone: "detail" },
              { id: "received", header: "Received", sort: "received", numeric: true, th: { className: wideOnly }, className: wideOnly, cell: (it) => estimated(it, it.receivedBytes), phone: "hidden" },
              { id: "sent", header: "Sent", sort: "sent", numeric: true, th: { className: wideOnly }, className: wideOnly, cell: (it) => estimated(it, it.sentBytes), phone: "hidden" },
              {
                id: "total",
                header: "Total",
                sort: "total",
                numeric: true,
                cell: (it) => estimated(it, it.totalBytes),
                phone: { slot: "value", cell: (it) => <span>{estimated(it, it.totalBytes)}</span> },
              },
              {
                id: "flows",
                header: "Flows",
                sort: "flows",
                numeric: true,
                cell: (it) => formatNumber(Math.round(it.flows)),
                phone: { slot: "value", cell: (it) => <span className="text-xs text-muted-foreground">{formatNumber(Math.round(it.flows))} Flows</span> },
              },
              { id: "hosts", header: "Local Hosts", sort: "hosts", numeric: true, cell: (it) => it.localHosts, phone: "hidden" },
            ]}
            sort={{ by: sort, onSort }}
            open={(it) => ({ to: `/remote/${it.remoteIp}` + pivotSearch(search) })}
          />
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
