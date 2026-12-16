import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Pencil, Plus, Tag, X } from "lucide-react"
import { useState, type FormEvent, type ReactNode } from "react"
import { Link, useLocation, useParams } from "react-router"

import { InfoHint } from "@/components/info-hint"
import { AuditHistoryLink } from "@/components/audit-log-card"
import { LabelForm } from "@/components/host-label-form"
import { BarList, BarRow } from "@/components/bar-list"
import { BytesCells, BytesHeads, DataTable, type BytesColumn } from "@/components/bytes-table"
import { DomainsCard } from "@/components/domains-card"
import { HostDNSCard } from "@/pages/dns-pages"
import { HostLink } from "@/components/host"
import { DeviceLogsCard } from "@/components/log-link-cards"
import { MuteButton } from "@/components/notification-mute"
import { Field, FormActions, FormError, Page, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Stat, StatGrid } from "@/components/stat"
import { CoverageNote, RemoteIPLink } from "@/components/remote"
import { ReverseDNS } from "@/components/reverse-dns"
import { ServicePort } from "@/components/service-port"
import { EstimateNote } from "@/components/estimate"
import { SortableHead } from "@/components/sortable-head"
import { TrafficChart, type TrafficSeries } from "@/components/traffic-chart"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Skeleton } from "@/components/ui/skeleton"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { fetchDevice, fetchFirstSeen, fetchDevicesAt, setDeviceLabel, mergeDevice, splitDevice, createHostLabel, deleteHostLabel, fetchHostRemoteIPs, fetchHostSummary, fetchHostTraffic, type HostItem, type Device, type FirstSeen, type HostName } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { useExporterFilter } from "@/lib/exporter-filter"
import { bytesOf, formatBytes, formatNumber } from "@/lib/format"
import { hostPath, useHostLabels, useHostNames, useLabelInvalidation } from "@/lib/hosts"
import { deviceLabelsKey, useDeviceLabels } from "@/lib/devices"
import { useReverseDNS } from "@/lib/reverse-dns"
import { serviceKey, useServiceNames } from "@/lib/services"
import { sortRows, useSort } from "@/lib/sort"
import { usePageSubject } from "@/hooks/use-page-subject"
import { resolveRange, useTimeRange } from "@/lib/time-range"
import { useSaveMutation } from "@/lib/query-client"

const trafficSeries: TrafficSeries<"receivedBps" | "sentBps">[] = [
  { key: "receivedBps", label: "Received", color: "var(--chart-1)" },
  { key: "sentBps", label: "Sent", color: "var(--chart-2)" },
]

export function LocalHostPage() {
  const host = useParams()["*"] ?? ""
  const names = useHostNames([host])
  usePageSubject(names[host]?.name || host)
  return (
    <Page>
      <IdentityCard host={host} name={names[host]} />
      <HostBody host={host} />
    </Page>
  )
}

/** A Device: everything its addresses did, together. */
export function DevicePage() {
  const { mac = "" } = useParams()
  return (
    <Page actions={<AuditHistoryLink filter={{ target: mac.toLowerCase() }} />}>
      <DeviceIdentityCard mac={mac.toLowerCase()} />
      <FirstSeenCard mac={mac.toLowerCase()} />
      <DeviceLogsCard mac={mac.toLowerCase()} />
      <HostBody host={`device:${mac.toLowerCase()}`} />
    </Page>
  )
}

/**
 * What a Local Host, or a Device ("device:<mac>"), did: its traffic, Peers, DNS, domains,
 * ports and where its Remote IPs are.
 */
function HostBody({ host }: { host: string }) {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const bounds = () => ({ ...resolveRange(range), exporter })
  const summary = useQuery({
    queryKey: ["host-summary", host, range.value, exporter],
    queryFn: ({ signal }) => fetchHostSummary(host, bounds(), signal),
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  const traffic = useQuery({
    queryKey: ["host-traffic", host, range.value, exporter],
    queryFn: ({ signal }) => fetchHostTraffic(host, bounds(), signal),
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  const serviceNames = useServiceNames(
    (summary.data?.result.ports ?? []).map((p) => ({ protocol: p.protocol ?? 0, port: p.servicePort ?? 0 })),
  )
  const label = range.phrase

  return (
    <>
      <Card refreshing={summary.isPlaceholderData || traffic.isPlaceholderData}>
        <CardHeader>
          <CardTitle>Traffic</CardTitle>
          <CardDescription>What it received and sent, {label}, with Remote IPs and other Local Hosts.</CardDescription>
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
      {summary.data && (host.includes("/") || host.startsWith("device:")) && (
        <AddressesCard addresses={summary.data.result.addresses} />
      )}
      {/* Side by side only where a table of addresses, names and three byte columns fits in half. */}
      <div className="grid items-start gap-6 2xl:grid-cols-2">
        <RemotePeersCard host={host} label={label} />
        <LocalPeersCard query={summary} peers={summary.data?.result.localPeers} label={label} />
      </div>
      <HostDNSCard host={host} />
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

/** The Local Host's Host Name, where it came from, and its Host Label. */
function IdentityCard({ host, name }: { host: string; name?: HostName }) {
  const canLabel = useCan("labels:write")
  const { search } = useLocation()
  const [editing, setEditing] = useState(false)
  const invalidate = useLabelInvalidation()
  const own = name?.label && name.label.prefix === host ? name.label : undefined
  const labels = useHostLabels()
  const ownLabel = own && labels.data?.labels.find((l) => l.id === own.id)
  const confirm = useConfirm()
  const remove = useSaveMutation({
    mutationFn: () => deleteHostLabel(own!.id),
    onSuccess: invalidate,
  }, {
    success: `Host Label ${own?.name} removed.`,
    undo: async () => {
      await createHostLabel({ prefix: host, name: own!.name })
      invalidate()
    },
    failed: "Couldn't remove the Host Label",
  })
  const isPrefix = host.includes("/")

  let origin: ReactNode
  if (!name || name.status === "pending") {
    origin = <ReverseDNS name={name} className="h-4 w-40" />
  } else if (name.source === "label" && name.label && !own) {
    origin = (
      <span>
        Named by the Host Label on{" "}
        <Link to={{ pathname: hostPath(name.label.prefix), search }} className="font-mono underline underline-offset-4">
          {name.label.prefix}
        </Link>
        , which this address is in.
      </span>
    )
  } else if (name.source === "label") {
    origin = <span>Named by a Host Label.</span>
  } else if (name.source === "dns") {
    origin = <span>Named by reverse DNS. A Host Label would win over it.</span>
  } else if (isPrefix) {
    origin = <span>A prefix with no Host Label.</span>
  } else {
    origin = (
      <span>{name.status === "failed" ? "Reverse DNS didn't answer; trying again later." : "No reverse DNS name."}</span>
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex min-w-0 flex-wrap items-center gap-2 text-lg break-all">
          {name?.name ? name.name : <span className="font-mono">{host}</span>}
          {name?.source === "label" && (
            <Badge variant="secondary">
              <Tag />
              Host Label
            </Badge>
          )}
        </CardTitle>
        <CardDescription className="flex flex-col gap-0.5">
          {name?.name && <span className="font-mono text-sm text-foreground">{host}</span>}
          {origin}
          {!host.includes("/") && <DeviceOfAddress address={host} />}
        </CardDescription>
        {!editing && canLabel && (
          <CardAction className="flex gap-1">
            {/* Icons alone on a phone, so the Host Name keeps the width. */}
            <Button
              size="sm"
              variant="outline"
              onClick={() => setEditing(true)}
              disabled={!!own && !ownLabel}
              aria-label={own ? "Edit label" : "Add label"}
            >
              {own ? <Pencil /> : <Plus />}
              <span className="hidden sm:inline">{own ? "Edit label" : "Add label"}</span>
            </Button>
            {own && (
              <Button
                size="sm"
                variant="ghost"
                onClick={async () => {
                  const ok = await confirm({
                    title: `Remove the Host Label ${own.name}?`,
                    body: <p>{host} loses the name {own.name}. Add the label again to bring it back.</p>,
                    confirmLabel: "Remove label",
                    destructive: true,
                  })
                  if (ok) remove.mutate()
                }}
                disabled={remove.isPending}
                aria-label="Remove label"
              >
                <X />
                <span className="hidden sm:inline">Remove label</span>
              </Button>
            )}
          </CardAction>
        )}
      </CardHeader>
      {(editing || remove.error) && (
        <CardContent>
          {editing && <LabelForm label={ownLabel} prefix={host} onDone={() => setEditing(false)} />}
          <FormError error={remove.error} />
        </CardContent>
      )}
    </Card>
  )
}

function AddressesCard({ addresses }: { addresses: { address: string; receivedBytes: number; sentBytes: number; totalBytes: number }[] }) {
  const names = useHostNames(addresses.map((a) => a.address))
  const [sort, onSort] = useSort<"address" | BytesColumn>({ key: "total", asc: false }, ["address"])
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
          <DataTable
            head={
              <>
                <SortableHead column="address" sort={sort} onSort={onSort}>
                  Address
                </SortableHead>
                <BytesHeads sort={sort} onSort={onSort} />
              </>
            }
          >
            {rows.map((a) => (
              <TableRow key={a.address}>
                <TableCell>
                  {/* The prefix's label names every address in it; reverse DNS may know more. */}
                  <HostLink host={a.address} name={names[a.address]?.source === "dns" ? names[a.address] : undefined} />
                </TableCell>
                <BytesCells item={a} />
              </TableRow>
            ))}
          </DataTable>
        )}
      </CardContent>
    </Card>
  )
}

type SummaryQuery = { isPending: boolean; isError: boolean; error: Error | null }

function LocalPeersCard({ query, peers = [], label }: { query: SummaryQuery; peers?: HostItem[]; label: string }) {
  const names = useHostNames(peers.map((p) => p.host ?? ""))
  const [sort, onSort] = useSort<"host" | BytesColumn>({ key: "total", asc: false }, ["host"])
  const rows = sortRows(peers, (p) => (sort.key === "host" ? (names[p.host ?? ""]?.name ?? p.host) : bytesOf(p, sort.key)), sort.asc)
  return (
    <Card>
      <CardHeader>
        <CardTitle>Local Peers</CardTitle>
        <CardDescription>Other Local Hosts it talked to, {label}.</CardDescription>
      </CardHeader>
      <CardContent>
        {query.isPending ? (
          <SectionSkeleton rows={4} />
        ) : query.isError ? (
          <QueryError title="Couldn't load its Local Peers" error={query.error!} />
        ) : peers.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Internal traffic in this time range.</p>
        ) : (
          <DataTable
            head={
              <>
                <SortableHead column="host" sort={sort} onSort={onSort}>
                  Local Host
                </SortableHead>
                <BytesHeads sort={sort} onSort={onSort} />
              </>
            }
          >
            {rows.map((it) => (
              <TableRow key={it.host}>
                <TableCell className="max-w-64">
                  <HostLink host={it.host ?? ""} name={names[it.host ?? ""]} addresses={it.addresses} />
                </TableCell>
                <BytesCells item={it} />
              </TableRow>
            ))}
          </DataTable>
        )}
      </CardContent>
    </Card>
  )
}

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

function RemotePeersCard({ host, label }: { host: string; label: string }) {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  // Byte columns rank on the server (the top 20 by that column); Remote IP sorts those.
  const [sort, onSort] = useSort<"ip" | BytesColumn>({ key: "total", asc: false }, ["ip"])
  const server = sort.key === "ip" ? { by: "total" as BytesColumn, asc: false } : { by: sort.key, asc: sort.asc }
  const query = useQuery({
    queryKey: ["host-remote-ips", host, range.value, exporter, server.by, server.asc],
    queryFn: ({ signal }) => fetchHostRemoteIPs(host, { ...resolveRange(range), exporter }, server.by, server.asc, signal),
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  const names = useReverseDNS(query.data?.result.items.map((i) => i.remoteIp) ?? [])
  const fetched = query.data?.result.items ?? []
  const rows = sort.key === "ip" ? sortRows(fetched, (i) => i.remoteIp, sort.asc) : fetched
  return (
    <Card refreshing={query.isPlaceholderData}>
      <CardHeader>
        <CardTitle>Remote IPs</CardTitle>
        <CardDescription>The busiest Remote IPs it talked to, {label}.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {query.isPending ? (
          <SectionSkeleton rows={4} />
        ) : query.isError ? (
          <QueryError title="Couldn't load its Remote IPs" error={query.error} />
        ) : query.data.result.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">No traffic with Remote IPs in this time range.</p>
        ) : (
          <DataTable
            head={
              <>
                <SortableHead column="ip" sort={sort} onSort={onSort}>
                  Remote IP
                </SortableHead>
                <BytesHeads sort={sort} onSort={onSort} />
              </>
            }
          >
            {rows.map((it) => (
              <TableRow key={it.remoteIp}>
                <TableCell className="max-w-64">
                  <div className="flex flex-col gap-0.5">
                    <RemoteIPLink ip={it.remoteIp} />
                    <ReverseDNS name={names[it.remoteIp]} />
                  </div>
                </TableCell>
                <BytesCells item={it} />
              </TableRow>
            ))}
          </DataTable>
        )}
        {query.data && <CoverageNote coverage={query.data.result} rangeFrom={resolveRange(range).from} />}
      </CardContent>
    </Card>
  )
}

/** A Device's identity: its name, MAC, maker, and every address it used. */
function DeviceIdentityCard({ mac }: { mac: string }) {
  const canLabel = useCan("labels:write")
  const { search } = useLocation()
  const device = useQuery({ queryKey: ["device", mac], queryFn: ({ signal }) => fetchDevice(mac, signal), refetchInterval: 60_000 })
  const addresses = device.data?.addresses ?? []
  const names = useHostNames(addresses.map((a) => a.address))
  const current = addresses[0]?.address
  const label = useDeviceLabels()[mac]
  const name = current ? names[current]?.name : undefined
  const title = label ?? name ?? (device.data?.vendor ? `${device.data.vendor} device` : mac)
  usePageSubject(title)
  const [editing, setEditing] = useState(false)
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2">
          {title}
          {device.data?.privateMac && (
            <Badge variant="outline" title="A randomized MAC address: it may change, so this Device may show up again under another one">
              Private address
            </Badge>
          )}
        </CardTitle>
        <CardDescription className="flex flex-wrap gap-x-3">
          <span className="font-mono text-ident">{mac}</span>
          {device.data?.vendor && <span>{device.data.vendor}</span>}
          {device.data?.privateMac && <span>No vendor: randomized MAC addresses carry none.</span>}
        </CardDescription>
        {!device.data?.router && (
          <CardAction className="flex gap-2">
            <MuteButton subject={mac} name={title} compact />
            {!editing && canLabel && (
              <Button size="sm" variant="outline" onClick={() => setEditing(true)} aria-label={label ? "Rename" : "Name it"}>
                {label ? <Pencil /> : <Plus />}
                <span className="hidden sm:inline">{label ? "Rename" : "Name it"}</span>
              </Button>
            )}
          </CardAction>
        )}
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {editing && <DeviceLabelForm mac={mac} label={label} onDone={() => setEditing(false)} />}
        {device.isPending ? (
          <SectionSkeleton rows={2} />
        ) : device.isError ? (
          <QueryError title={`Couldn't load ${mac}`} error={device.error} />
        ) : device.data.router ? (
          <p className="text-sm text-muted-foreground">
            This MAC address is a router's: Flows are never counted for it, but for the hosts behind it.
          </p>
        ) : addresses.length === 0 ? (
          <p className="text-sm text-muted-foreground">No addresses known for this Device yet.</p>
        ) : (
          <DataTable
            head={
              <>
                <TableHead>Address</TableHead>
                <TableHead>First seen</TableHead>
                <TableHead>Last seen</TableHead>
              </>
            }
          >
            {addresses.map((a) => (
              <TableRow key={a.address}>
                <TableCell className="max-w-72">
                  <HostLink host={a.address} name={names[a.address]} />
                </TableCell>
                <TableCell>
                  <TimeAgo iso={a.firstSeen} now={device.dataUpdatedAt} />
                </TableCell>
                <TableCell>
                  <TimeAgo iso={a.lastSeen} now={device.dataUpdatedAt} />
                </TableCell>
              </TableRow>
            ))}
          </DataTable>
        )}
        {device.data?.neighbors && device.data.neighbors.length > 0 && (
          <div className="flex flex-col gap-1 text-sm">
            <span className="font-medium">Seen on the network</span>
            {device.data.neighbors.map((n) => (
              <span key={`${n.source}/${n.address}`} className="text-muted-foreground">
                In the neighbor table of{" "}
                <Link to={{ pathname: `/snmp/${encodeURIComponent(n.source)}`, search }} className="text-foreground underline underline-offset-4">
                  {n.sourceName ?? n.source}
                </Link>
                {n.interface && (
                  <>
                    {" "}on <span className="font-mono text-ident text-foreground">{n.interface}</span>
                  </>
                )}{" "}
                as <span className="font-mono text-ident text-foreground">{n.address}</span>, last{" "}
                <TimeAgo iso={n.lastSeen} now={device.dataUpdatedAt} />.
              </span>
            ))}
          </div>
        )}
        {device.data?.mergedInto && (
          <p className="text-sm">
            This MAC address now counts as the Device{" "}
            <Link to={{ pathname: `/devices/${device.data.mergedInto}`, search }} className="font-mono underline underline-offset-4">
              {device.data.mergedInto}
            </Link>
            .
          </p>
        )}
        {device.data && !device.data.router && !device.data.mergedInto && (
          <MergedMACs mac={mac} merged={device.data.merged ?? []} now={device.dataUpdatedAt} />
        )}
        {label ? (
          <p className="text-xs text-muted-foreground">Named by you; the name follows the Device to every address it uses.</p>
        ) : name && (
          <p className="text-xs text-muted-foreground">
            Named after its current address,{" "}
            <Link to={{ pathname: hostPath(current!), search }} className="font-mono underline underline-offset-4">
              {current}
            </Link>
            .
          </p>
        )}
      </CardContent>
    </Card>
  )
}

/** On a single address's page: the Device that uses it, if Flowmon knows one. */
const firstSeenKinds: Record<FirstSeen["dimension"], string> = {
  asn: "ASN Owner",
  country: "Country",
  domain: "Registrable Domain",
  inbound_port: "Inbound Service Port",
}

const firstSeenCollapsed = 10

function firstSeenName(it: FirstSeen) {
  switch (it.dimension) {
    case "asn":
      return `AS${it.value}${it.owner ? ` ${it.owner}` : ""}`
    case "country":
      return `${countryName(it.value)} (${it.value})`
    default:
      return it.value
  }
}

/** What the Device did for the first time: new ASN Owners, countries, domains and inbound ports. */
function FirstSeenCard({ mac }: { mac: string }) {
  const [all, setAll] = useState(false)
  const query = useQuery({ queryKey: ["device-first-seen", mac], queryFn: ({ signal }) => fetchFirstSeen(mac, signal), refetchInterval: 60_000 })
  const items = query.data?.items ?? []
  const shown = all ? items : items.slice(0, firstSeenCollapsed)
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-1.5">
          First seen
          <InfoHint title="First seen">
            The first time this Device talked to an ASN Owner or country, used a Registrable Domain, or received traffic on a
            Service Port. Flowmon notices these a few minutes after they happen.
          </InfoHint>
        </CardTitle>
        <CardDescription>What this Device did for the first time, newest first.</CardDescription>
      </CardHeader>
      <CardContent>
        {query.isPending ? (
          <SectionSkeleton rows={3} />
        ) : query.isError ? (
          <QueryError title="Couldn't load what it did first" error={query.error} />
        ) : items.length === 0 ? (
          <p className="text-sm text-muted-foreground">Nothing recorded yet.</p>
        ) : (
          <div className="flex flex-col gap-3">
            <DataTable
              head={
                <>
                  <TableHead>What</TableHead>
                  <TableHead>First seen</TableHead>
                  <TableHead className="hidden sm:table-cell">Last seen</TableHead>
                </>
              }
            >
              {shown.map((it) => (
                <TableRow key={`${it.dimension}/${it.value}`}>
                  <TableCell>
                    <div className="flex min-w-0 flex-col gap-0.5 sm:flex-row sm:items-baseline sm:gap-2">
                      <span className="text-xs text-muted-foreground sm:w-40 sm:shrink-0">{firstSeenKinds[it.dimension]}</span>
                      <span className="truncate font-medium">{firstSeenName(it)}</span>
                    </div>
                  </TableCell>
                  <TableCell className="whitespace-nowrap">
                    <TimeAgo iso={it.firstSeen} now={query.dataUpdatedAt} />
                  </TableCell>
                  <TableCell className="hidden whitespace-nowrap sm:table-cell">
                    <TimeAgo iso={it.lastSeen} now={query.dataUpdatedAt} />
                  </TableCell>
                </TableRow>
              ))}
            </DataTable>
            {items.length > firstSeenCollapsed && (
              <Button type="button" size="sm" variant="ghost" className="self-start" onClick={() => setAll(!all)}>
                {all ? "Show fewer" : `Show all ${items.length}`}
              </Button>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  )
}

function DeviceOfAddress({ address }: { address: string }) {
  const { search } = useLocation()
  const query = useQuery({ queryKey: ["devices-at", address], queryFn: ({ signal }) => fetchDevicesAt(address, signal) })
  const d = query.data?.devices[0]
  if (!d) return null
  return (
    <span className="text-sm">
      Device:{" "}
      <Link to={{ pathname: `/devices/${d.mac}`, search }} className="font-mono text-ident underline underline-offset-4">
        {d.mac}
      </Link>
      {d.vendor && <span className="text-muted-foreground"> · {d.vendor}</span>}
      {query.data && query.data.devices.length > 1 && (
        <span className="text-muted-foreground"> · {query.data.devices.length - 1} more used it before</span>
      )}
    </span>
  )
}

/** Names a Device, or removes its name. The name is kept in the App Store, by MAC. */
function DeviceLabelForm({ mac, label, onDone }: { mac: string; label?: string; onDone: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(label ?? "")
  const save = useSaveMutation({
    mutationFn: (next: string) => setDeviceLabel(mac, next),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: deviceLabelsKey })
      onDone()
    },
  }, {
    success: (next) => (next ? "Device name saved." : "Device name removed."),
    undo: async () => {
      await setDeviceLabel(mac, label ?? "")
      void queryClient.invalidateQueries({ queryKey: deviceLabelsKey })
    },
    failed: "Couldn't save the Device name",
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate(name.trim())
  }
  return (
    <form noValidate onSubmit={submit} className="flex flex-col gap-3">
      <Field id={`device-name-${mac}`} label="Name" hint="Shown instead of its address's name or vendor, at every address it uses.">
        <Input
          id={`device-name-${mac}`}
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={64}
          placeholder="e.g. Living room TV"
          autoFocus
        />
      </Field>
      <FormError error={save.error} />
      <FormActions>
        {label && (
          <Button type="button" variant="ghost" className="mr-auto" disabled={save.isPending} onClick={() => save.mutate("")}>
            <X />
            Remove name
          </Button>
        )}
        <Button type="button" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={save.isPending || !name.trim()}>
          Save
        </Button>
      </FormActions>
    </form>
  )
}

/**
 * The MAC addresses counted as this Device, with Undo, and a form to merge another one in:
 * Private Addresses rotate, so one device can show up under several.
 */
function MergedMACs({ mac, merged, now }: { mac: string; merged: NonNullable<Device["merged"]>; now: number }) {
  const canLabel = useCan("labels:write")
  const queryClient = useQueryClient()
  const [other, setOther] = useState("")
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ["device"] })
    void queryClient.invalidateQueries({ queryKey: ["top"] })
  }
  const merge = useSaveMutation({
    mutationFn: () => mergeDevice(other.trim().toLowerCase(), mac),
    onSuccess: () => {
      setOther("")
      refresh()
    },
  }, {
    success: "MAC address merged into this Device.",
    undo: async () => {
      await splitDevice(other.trim().toLowerCase())
      refresh()
    },
    failed: "Couldn't merge the MAC address",
  })
  const split = useSaveMutation({
    mutationFn: (m: string) => splitDevice(m),
    onSuccess: refresh,
  }, { success: "MAC address split off.", failed: "Couldn't split the MAC address" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    merge.mutate()
  }
  return (
    <div className="flex flex-col gap-3">
      {merged.length > 0 && (
        <DataTable
          head={
            <>
              <TableHead>Also counted as this Device</TableHead>
              <TableHead>Why</TableHead>
              <TableHead>Since</TableHead>
              <TableHead><span className="sr-only">Actions</span></TableHead>
            </>
          }
        >
          {merged.map((m) => (
            <TableRow key={m.mac}>
              <TableCell className="font-mono text-ident">{m.mac}</TableCell>
              <TableCell className="text-sm">
                {m.reason === "auto" ? "A new Private Address with the same name, after this one went quiet" : "Merged by hand"}
              </TableCell>
              <TableCell>
                <TimeAgo iso={m.mergedAt} now={now} />
              </TableCell>
              <TableCell className="text-right">
                {canLabel && (
                  <Button size="sm" variant="ghost" disabled={split.isPending} onClick={() => split.mutate(m.mac)}>
                    Undo
                  </Button>
                )}
              </TableCell>
            </TableRow>
          ))}
        </DataTable>
      )}
      {canLabel && (
        <form noValidate onSubmit={submit} className="flex flex-wrap items-end gap-2">
          <Field id={`merge-${mac}`} label="Merge another MAC address into this Device">
            <Input
              id={`merge-${mac}`}
              value={other}
              onChange={(e) => setOther(e.target.value)}
              placeholder="aa:bb:cc:dd:ee:ff"
              className="w-56 font-mono"
            />
          </Field>
          <Button type="submit" size="sm" variant="outline" disabled={merge.isPending || !other.trim()}>
            Merge
          </Button>
        </form>
      )}
      <p className="-mt-1 text-xs text-muted-foreground">For one device that shows up under several MACs: Private Addresses rotate.</p>
      <FormError error={merge.error ?? split.error} />
    </div>
  )
}
