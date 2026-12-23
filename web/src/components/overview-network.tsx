import { useQuery } from "@tanstack/react-query"
import { useState } from "react"

import { BarList, BarRow } from "@/components/bar-list"
import { Link } from "@/components/link"
import { NamedHost } from "@/components/named"
import { QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { TrafficChart } from "@/components/traffic-chart"
import { NamedStatus, Status } from "@/components/status"
import { Badge } from "@/components/ui/badge"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Segmented } from "@/components/ui/segmented"
import { type DeviceHealthSummary, type DNSName, type InterfaceProblem } from "@/lib/api"
import { dnsColors } from "@/lib/chart-colors"
import { formatBitsPerSecond, formatNumber } from "@/lib/format"
import { useLocalName } from "@/lib/names"
import { dnsQuery } from "@/lib/queries"
import { useUsageNow } from "@/lib/overview"
import { useSteadyRank } from "@/lib/steady-rank"
import { useTimeRange } from "@/lib/time-range"
import { cn } from "@/lib/utils"

/** Who is behind a domain's traffic: the Device's name, else the host's. */
function Who({ mac, host }: { mac?: string; host: string }) {
  const found = useLocalName(host, { device: mac ? { mac } : undefined })
  return <span className="truncate text-xs text-muted-foreground">{found.name ?? host}</span>
}

const usageRows = 5

const usageTotal = (row: { inBps: number; outBps: number }) => row.inBps + row.outBps

/**
 * The Devices and domains behind the last few minutes' traffic with the internet. The answer has more of them than
 * are shown, so one in close competition for the last place keeps it instead of coming and going.
 */
export function UsageNowCard() {
  const query = useUsageNow()
  const devices = useSteadyRank(query.data?.devices ?? [], (d) => d.mac ?? d.host, usageTotal, usageRows)
  const domains = useSteadyRank(query.data?.domains ?? [], (d) => d.domain, usageTotal, usageRows)
  // Two Devices can use one address within the window; then the MAC tells their rows apart.
  const sameAddress = (host: string) => devices.filter((d) => d.host === host).length > 1
  const mostOfDevices = Math.max(...devices.map(usageTotal))
  const mostOfDomains = Math.max(...domains.map(usageTotal))
  return (
    <Card className="min-w-0">
      <CardHeader>
        <CardTitle>Who is using it now</CardTitle>
        <CardDescription>The Devices and domains behind the last 5 minutes' traffic with the internet.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-5">
        <RefreshError what="who is using it" query={query} />
        {query.isPending ? (
          <SectionSkeleton rows={5} />
        ) : query.isLoadingError ? (
          <QueryError title="Couldn't load who is using it" error={query.error} />
        ) : devices.length === 0 ? (
          <p className="text-sm text-muted-foreground">No traffic with the internet in the last 5 minutes.</p>
        ) : (
          <>
            <BarList updatedAt={query.dataUpdatedAt}>
              {devices.map((d) => (
                <BarRow
                  key={d.mac ?? d.host}
                  label={
                    <NamedHost
                      address={d.host}
                      device={d.mac ? { mac: d.mac, vendor: d.vendor, privateMac: d.privateMac } : undefined}
                      detail={sameAddress(d.host) ? (d.mac ?? "unknown MAC") : undefined}
                      // Two lines high with or without a name, so the rows under it stay put.
                      className="h-10 justify-center"
                    />
                  }
                  total={usageTotal(d)}
                  received={d.inBps}
                  sent={d.outBps}
                  max={mostOfDevices}
                  format={formatBitsPerSecond}
                />
              ))}
            </BarList>
            {domains.length > 0 && (
              <div className="flex flex-col gap-3 border-t pt-4">
                <BarList>
                  {domains.map((d) => (
                    <BarRow
                      key={d.domain}
                      label={
                        <span className="flex min-w-0 items-baseline gap-2">
                          <Link
                            to={`/dns/${encodeURIComponent(d.domain)}`}
                            className="truncate font-mono text-ident underline-offset-4 hover:underline"
                          >
                            {d.domain}
                          </Link>
                          <Who mac={d.topMac} host={d.topHost} />
                        </span>
                      }
                      total={usageTotal(d)}
                      received={d.inBps}
                      sent={d.outBps}
                      max={mostOfDomains}
                      format={formatBitsPerSecond}
                    />
                  ))}
                </BarList>
              </div>
            )}
          </>
        )}
      </CardContent>
    </Card>
  )
}

const percent = (v: number) => `${v.toFixed(0)} %`

/** The hottest temperature sensor a device reports, if any. */
function hottest(metrics: Record<string, number>) {
  const temps = Object.entries(metrics).filter(([k]) => k.startsWith("temperature:"))
  return temps.length > 0 ? Math.max(...temps.map(([, v]) => v)) : undefined
}

function uptime(seconds: number) {
  if (seconds >= 2 * 86400) return `${Math.floor(seconds / 86400)} days`
  if (seconds >= 2 * 3600) return `${Math.floor(seconds / 3600)} h`
  return `${Math.max(1, Math.floor(seconds / 60))} min`
}

/** Each SNMP device's CPU, memory and temperature, and restarts in the last day; the first one leads. */
export function DeviceHealthCard({ devices, fetched }: { devices: DeviceHealthSummary[]; fetched: number }) {
  // The device that reports the most leads: usually the router.
  const ranked = [...devices].sort((a, b) => Object.keys(b.metrics).length - Object.keys(a.metrics).length)
  const [main, ...rest] = ranked
  return (
    <Card className="min-w-0">
      <CardHeader>
        <CardTitle>Device health</CardTitle>
        <CardDescription>What each SNMP device reports about itself, each minute.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-2 text-sm">
        {[main, ...rest].map((d, i) => (
          <div
            key={d.source}
            className={cn("flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1", i > 0 && "border-t pt-2")}
          >
            <Link
              to={`/snmp/${encodeURIComponent(d.source)}`}
              className="underline-offset-4 hover:underline"
            >
              {d.name}
            </Link>
            <DeviceLine d={d} fetched={fetched} />
          </div>
        ))}
      </CardContent>
    </Card>
  )
}

/** A device's state in a line: polling problems, a recent restart, then its readings, values stronger than labels. */
function DeviceLine({ d, fetched }: { d: DeviceHealthSummary; fetched: number }) {
  const m = d.metrics
  const temp = hottest(m)
  const memory = m.memory_total ? (100 * (m.memory_used ?? 0)) / m.memory_total : undefined
  const parts: { label?: string; value: string }[] = []
  if (m.cpu !== undefined) parts.push({ label: "CPU", value: percent(m.cpu) })
  if (memory !== undefined) parts.push({ label: "Memory", value: percent(memory) })
  if (temp !== undefined) parts.push({ value: `${temp.toFixed(0)} °C` })
  if (m.uptime !== undefined) parts.push({ label: "up", value: uptime(m.uptime) })
  if (m.wifi_clients !== undefined) parts.push({ value: `${formatNumber(m.wifi_clients)} Wi-Fi clients` })
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground tabular-nums">
      {d.state === "failing" && <NamedStatus status="failing" />}
      {d.restarts.length > 0 && (
        <Badge variant="warning">
          Restarted <TimeAgo iso={d.restarts[0]} now={fetched} />
        </Badge>
      )}
      {parts.map((p, i) => (
        <span key={i}>
          {i > 0 && <span aria-hidden> · </span>}
          {p.label && `${p.label} `}
          <span className="font-medium text-foreground">{p.value}</span>
        </span>
      ))}
      {parts.length === 0 && d.restarts.length === 0 && d.state !== "failing" && "No readings yet"}
    </span>
  )
}

/** Interfaces that are down, or had errors or discards in the last hour, on any SNMP device. */
export function InterfaceProblemsCard({ problems }: { problems: InterfaceProblem[] }) {
  return (
    <Card className="min-w-0">
      <CardHeader>
        <CardTitle>Interface problems</CardTitle>
        <CardDescription>Down interfaces, and errors or discards in the last hour.</CardDescription>
      </CardHeader>
      <CardContent>
        {problems.length === 0 ? (
          <p className="text-sm text-muted-foreground">None: every named interface is up and clean.</p>
        ) : (
          <ul className="flex flex-col divide-y text-sm">
            {problems.slice(0, 8).map((p) => (
              <li key={`${p.source}/${p.ifIndex}`} className="flex items-start justify-between gap-3 py-2 first:pt-0">
                <span className="min-w-0">
                  <Link
                    to={`/snmp/${encodeURIComponent(p.source)}`}
                    className="underline-offset-4 hover:underline"
                  >
                    {p.sourceName}
                  </Link>{" "}
                  · <span className="font-mono text-ident">{p.name}</span>
                  {p.alias && <span className="block truncate text-xs text-muted-foreground">{p.alias}</span>}
                </span>
                <span className="flex shrink-0 flex-wrap justify-end gap-1">
                  {p.down && <Status tone="failing" label="Down" />}
                  {p.errors > 0 && <Badge variant="warning">{formatNumber(p.errors)} errors</Badge>}
                  {p.discards > 0 && <Badge variant="warning">{formatNumber(p.discards)} discards</Badge>}
                </span>
              </li>
            ))}
          </ul>
        )}
        {problems.length > 8 && <p className="mt-2 text-xs text-muted-foreground">And {problems.length - 8} more.</p>}
      </CardContent>
    </Card>
  )
}

/** Lookups and blocks in the range, and the most blocked names. */
type DNSTop = "queried" | "blocked"

const dnsTops: { value: DNSTop; label: string }[] = [
  { value: "queried", label: "Most queried" },
  { value: "blocked", label: "Most blocked" },
]

const dnsTopKey = "flowmon-dns-top"

function readDNSTop(): DNSTop {
  try {
    const stored = localStorage.getItem(dnsTopKey)
    if (stored === "queried" || stored === "blocked") return stored
  } catch {
    // Storage can be unavailable (private mode, blocked cookies); fall back to Most blocked.
  }
  return "blocked"
}

/** The DNS card's top domains: the most looked up, split into answered and blocked, or the most blocked. */
function DNSTopList({ top, names, blocked }: { top: DNSTop; names: DNSName[]; blocked: DNSName[] }) {
  if (top === "queried") {
    return names.length > 0 ? (
      <BarList>
        {names.slice(0, 8).map((n) => (
          <BarRow
            key={n.name}
            label={<span className="truncate font-mono text-ident">{n.name}</span>}
            total={n.queries}
            received={n.queries - n.blocked}
            sent={n.blocked}
            max={names[0].queries}
            format={(v) => `${formatNumber(v)} lookups`}
            parts={["Answered", "Blocked"]}
            colors={[dnsColors.lookups, dnsColors.blocked]}
          />
        ))}
      </BarList>
    ) : (
      <p className="text-sm text-muted-foreground">No lookups in this time range.</p>
    )
  }
  return blocked.length > 0 ? (
    <BarList>
      {blocked.slice(0, 8).map((n) => (
        <BarRow
          key={n.name}
          label={<span className="truncate font-mono text-ident">{n.name}</span>}
          total={n.blocked}
          received={0}
          sent={n.blocked}
          max={blocked[0].blocked}
          format={(v) => `${formatNumber(v)} blocked`}
          colors={[dnsColors.lookups, dnsColors.blocked]}
        />
      ))}
    </BarList>
  ) : (
    <p className="text-sm text-muted-foreground">Nothing was blocked in this time range.</p>
  )
}

export function DNSOverviewCard() {
  const { range } = useTimeRange()
  const query = useQuery(dnsQuery(range))
  const s = query.data?.result
  const [top, setTopState] = useState<DNSTop>(readDNSTop)
  const setTop = (next: DNSTop) => {
    try {
      localStorage.setItem(dnsTopKey, next)
    } catch {
      // Not remembered; the choice still applies until the page reloads.
    }
    setTopState(next)
  }
  return (
    <Card className="min-w-0" refreshing={query.isPlaceholderData}>
      <CardHeader>
        <CardTitle>DNS</CardTitle>
        <CardDescription>Lookups and blocks, {range.phrase}.</CardDescription>
        <CardAction>
          <Link to="/dns" className="text-sm underline-offset-4 hover:underline">
            All DNS
          </Link>
        </CardAction>
      </CardHeader>
      <CardContent>
        <RefreshError what="DNS" query={query} className="mb-4" />
        {query.isPending ? (
          <SectionSkeleton rows={4} />
        ) : query.isLoadingError ? (
          <QueryError title="Couldn't load DNS" error={query.error} />
        ) : (
          <div className="grid gap-6 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
            <TrafficChart
              points={s!.points}
              series={[
                { key: "queries", label: "Lookups", color: dnsColors.lookups },
                { key: "blocked", label: "Blocked", color: dnsColors.blocked },
              ]}
              stepSeconds={s!.stepSeconds}
              rangeMs={range.ms}
              incompleteFrom={query.dataUpdatedAt - 15_000}
              format={(v) => `${formatNumber(Math.round(v))}/min`}
              noun="lookups"
              note={false}
              selectable={{ subject: { kind: "all" } }}
            />
            <div className="flex min-w-0 flex-col gap-3">
              <Segmented label="Top domains" options={dnsTops} value={top} onChange={setTop} />
              <DNSTopList top={top} names={s!.topNames} blocked={s!.topBlocked} />
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
