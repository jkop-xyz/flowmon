import { useQuery } from "@tanstack/react-query"
import { AlertTriangle, RotateCw, Search } from "lucide-react"
import { useState, type FormEvent } from "react"
import { Link, useNavigate, useLocation, useParams } from "react-router"

import { EstimateMark, EstimateNote } from "@/components/estimate"
import { SortableHead } from "@/components/sortable-head"
import { DBIPAttribution } from "@/components/geoip"
import { FlowDetailSheet, FlowTable } from "@/components/flow-table"
import { HostLink } from "@/components/host"
import { RemoteIPLogsCard } from "@/components/log-link-cards"
import { Page, QueryError, SectionSkeleton, Stat, TimeAgo } from "@/components/page"
import { CoverageNote, RemoteIPLink } from "@/components/remote"
import { ReverseDNS } from "@/components/reverse-dns"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import {
  fetchRDAP,
  fetchRemoteNames,
  fetchFlows,
  fetchRemoteIP,
  fetchRemoteIPs,
  type GeoInfo,
  type Registration,
  type RemoteDetail,
  type RemoteSort,
} from "@/lib/api"
import { countryName } from "@/lib/countries"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatBytes, formatDateTime, formatNumber } from "@/lib/format"
import { useGeoIP, usesDBIP } from "@/lib/geoip"
import { useHostNames } from "@/lib/hosts"
import { useReverseDNS } from "@/lib/reverse-dns"
import { sortRows, useSort } from "@/lib/sort"
import { resolveRange, useTimeRange } from "@/lib/time-range"

function countryLabel(code?: string) {
  return code ? `${countryName(code)} (${code})` : "Unknown"
}

function asnLabel(g: GeoInfo) {
  return g.asn ? `AS${g.asn}${g.asnOrg ? ` ${g.asnOrg}` : ""}` : "Unknown"
}

function DBIPNote() {
  const geoip = useGeoIP()
  if (!usesDBIP(geoip.data)) return null
  return (
    <p className="text-xs text-muted-foreground">
      <DBIPAttribution />
    </p>
  )
}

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
    <form onSubmit={submit} className="flex flex-col gap-1">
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
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  const rangeFrom = resolveRange(range).from
  const names = useReverseDNS(query.data?.result.items.map((i) => i.remoteIp) ?? [])
  const fetched = query.data?.result.items ?? []
  const items = !text
    ? fetched
    : sortRows(
        fetched,
        (it) => (sort.key === "ip" ? it.remoteIp : sort.key === "country" ? countryLabel(it.country) : asnLabel(it)),
        sort.asc,
      )
  const head = (column: RemoteColumn, label: string, numeric = false) => (
    <SortableHead column={column} sort={sort} onSort={onSort} numeric={numeric}>
      {label}
    </SortableHead>
  )

  return (
    <Page>
      <Card>
        <CardHeader className="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
          <div className="flex flex-col gap-1.5">
            <CardTitle>Remote IPs</CardTitle>
            <CardDescription>The busiest addresses on the internet side, {range.phrase}.</CardDescription>
          </div>
          <OpenIPForm />
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {query.isPending ? (
            <SectionSkeleton rows={8} />
          ) : query.isError ? (
            <QueryError title="Couldn't load Remote IPs" error={query.error} />
          ) : query.data.result.items.length === 0 ? (
            <p className="text-sm text-muted-foreground">No Flows with Remote IPs in this time range yet.</p>
          ) : (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    {head("ip", "Remote IP")}
                    {head("country", "Country")}
                    {head("asn", "ASN Owner")}
                    {head("received", "Received", true)}
                    {head("sent", "Sent", true)}
                    {head("total", "Total", true)}
                    {head("flows", "Flows", true)}
                    {head("hosts", "Local Hosts", true)}
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((it) => (
                    <TableRow key={it.remoteIp}>
                      <TableCell className="max-w-56">
                        <div className="flex flex-col gap-0.5">
                          <RemoteIPLink ip={it.remoteIp} />
                          <ReverseDNS name={names[it.remoteIp]} />
                        </div>
                      </TableCell>
                      <TableCell>{countryLabel(it.country)}</TableCell>
                      <TableCell className="max-w-52 truncate" title={asnLabel(it)}>
                        {asnLabel(it)}
                      </TableCell>
                      <TableCell className="text-right tabular-nums">
                        {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(it.receivedBytes)}
                      </TableCell>
                      <TableCell className="text-right tabular-nums">
                        {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(it.sentBytes)}
                      </TableCell>
                      <TableCell className="text-right tabular-nums">
                        {it.estimatedBytes ? <EstimateMark /> : null} {formatBytes(it.totalBytes)}
                      </TableCell>
                      <TableCell className="text-right tabular-nums">{formatNumber(Math.round(it.flows))}</TableCell>
                      <TableCell className="text-right tabular-nums">{it.localHosts}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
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
        </CardContent>
      </Card>
    </Page>
  )
}

export function RemoteIPPage() {
  const { ip = "" } = useParams()
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const detail = useQuery({
    queryKey: ["remote-ip", ip, range.value, exporter],
    queryFn: ({ signal }) => fetchRemoteIP(ip, { ...resolveRange(range), exporter }, signal),
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  const rangeFrom = resolveRange(range).from

  return (
    <Page>
      {detail.isPending ? (
        <SectionSkeleton rows={4} />
      ) : detail.isError ? (
        <QueryError title={`Couldn't load ${ip}`} error={detail.error} />
      ) : (
        <>
          <IdentityCard d={detail.data.result} />
          <RemoteIPLogsCard ip={ip} />
          <LookedUpAsCard ip={ip} />
          <RegistrationCard ip={ip} />
          <LocalHostsCard d={detail.data.result} rangeFrom={rangeFrom} label={range.phrase} />
        </>
      )}
      <FlowsCard ip={ip} />
    </Page>
  )
}

function IdentityCard({ d }: { d: RemoteDetail }) {
  const names = useReverseDNS([d.remoteIp])
  const name = names[d.remoteIp]
  // Today's lookup comes first; stored Flows keep what was known when they arrived.
  const now = d.current ?? d
  const storedDiffers =
    d.current && (d.country || d.asn) && (d.country !== d.current.country || d.asn !== d.current.asn)
  return (
    <Card>
      <CardHeader>
        <CardTitle className="font-mono text-lg">{d.remoteIp}</CardTitle>
        <CardDescription className="flex flex-col gap-0.5">
          {name?.status === "resolved" ? (
            <span className="font-mono text-sm text-foreground">{name.name}</span>
          ) : name?.status === "pending" || !name ? (
            <ReverseDNS name={name} className="h-4 w-40" />
          ) : (
            <span className="text-xs">{name.status === "failed" ? "Reverse DNS didn't answer; trying again later." : "No reverse DNS name."}</span>
          )}
          <span>
            {countryLabel(now.country)} · {asnLabel(now)}
          </span>
          {storedDiffers && (
            <span className="text-xs">
              Its Flows were stored as {countryLabel(d.country)} · {asnLabel(d)}; the GeoIP database has changed since.
            </span>
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
          <Stat label="Received from it" value={formatBytes(d.receivedBytes)} />
          <Stat label="Sent to it" value={formatBytes(d.sentBytes)} />
          <Stat label="Flows" value={formatNumber(Math.round(d.flows))} />
          <Stat label="Local Hosts" value={d.localHosts.length} />
        </div>
        <EstimateNote estimated={d.estimatedBytes} total={d.receivedBytes + d.sentBytes} />
        <DBIPNote />
      </CardContent>
    </Card>
  )
}

type LocalHostColumn = "host" | "received" | "sent" | "total" | "flows"

function LocalHostsCard({ d, rangeFrom, label }: { d: RemoteDetail; rangeFrom: Date; label: string }) {
  const names = useHostNames(d.localHosts.map((h) => h.host))
  const [sort, onSort] = useSort<LocalHostColumn>({ key: "total", asc: false }, ["host"])
  const value = (h: RemoteDetail["localHosts"][number]) =>
    ({ host: names[h.host]?.name ?? h.host, received: h.receivedBytes, sent: h.sentBytes, total: h.totalBytes, flows: h.flows })[
      sort.key
    ]
  const rows = sortRows(d.localHosts, value, sort.asc)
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
          <div className="overflow-x-auto rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  {head("host", "Local Host")}
                  {head("received", "Received", true)}
                  {head("sent", "Sent", true)}
                  {head("total", "Total", true)}
                  {head("flows", "Flows", true)}
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((h) => (
                  <TableRow key={h.host}>
                    <TableCell className="max-w-72">
                      <HostLink host={h.host} name={names[h.host]} exporterHost={h.localIsExporterHost} />
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{formatBytes(h.receivedBytes)}</TableCell>
                    <TableCell className="text-right tabular-nums">{formatBytes(h.sentBytes)}</TableCell>
                    <TableCell className="text-right tabular-nums">{formatBytes(h.totalBytes)}</TableCell>
                    <TableCell className="text-right tabular-nums">{formatNumber(Math.round(h.flows))}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
        <CoverageNote coverage={d} rangeFrom={rangeFrom} />
      </CardContent>
    </Card>
  )
}

function FlowsCard({ ip }: { ip: string }) {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const { search } = useLocation()
  const [selected, setSelected] = useState<string | null>(null)
  const query = useQuery({
    queryKey: ["flows", "remote", ip, range.value, exporter],
    queryFn: ({ signal }) =>
      fetchFlows({ ...resolveRange(range), exporter }, { remote: ip }, { sort: "end", asc: false, limit: 100, offset: 0 }, signal),
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  const rangeFrom = resolveRange(range).from
  const explorer = new URLSearchParams(search)
  explorer.set("remote", ip)
  const truncated = query.data?.rawFrom && new Date(query.data.rawFrom) > rangeFrom
  return (
    <Card>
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
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead className="text-right">Lookups</TableHead>
              <TableHead className="text-right">Local Hosts</TableHead>
              <TableHead>Last</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {query.data.names.map((n) => (
              <TableRow key={n.name}>
                <TableCell className="max-w-96 truncate font-mono text-ident" title={n.name}>
                  {n.name}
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
          </TableBody>
        </Table>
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
