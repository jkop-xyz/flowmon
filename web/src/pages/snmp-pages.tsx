import { useQuery } from "@tanstack/react-query"
import { useState } from "react"
import { Link, useLocation, useParams } from "react-router"

import { Diagnosis } from "@/components/diagnosis"
import { diagnosisOf } from "@/lib/diagnosis"
import { DetailTabs, type DetailTab } from "@/components/detail-tabs"
import { InfoHint } from "@/components/info-hint"
import { Page, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { TrafficChart, type TrafficSeries } from "@/components/traffic-chart"
import { NamedStatus, Status } from "@/components/status"
import { interfaceTone, sourceStatus } from "@/lib/status"
import { Stat, StatGrid } from "@/components/stat"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"
import { ResponsiveTable } from "@/components/responsive-table"
import { RowTitleLink } from "@/components/row-link"
import { TableRow } from "@/components/ui/table"
import {
  fetchDeviceHealth,
  fetchInterfaceSeries,
  fetchSNMPDevice,
  type HealthMetrics,
  type SNMPDevice,
  type SNMPInterface,
} from "@/lib/api"
import { formatBitsPerSecond, formatBytes, formatDateTime, formatNumber } from "@/lib/format"
import { sourcesLink } from "@/lib/sources"
import { usePageSubject } from "@/hooks/use-page-subject"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"
import type { WindowSubject } from "@/lib/window-pivots"

const series: TrafficSeries<"inBps" | "outBps">[] = [
  { key: "inBps", label: "In", color: "var(--chart-1)" },
  { key: "outBps", label: "Out", color: "var(--chart-2)" },
]

/** How full an interface is: its busier direction against its speed. */
function utilisation(i: SNMPInterface) {
  if (!i.now || !i.speed) return undefined
  return Math.max(i.now.inBps, i.now.outBps) / i.speed
}

/** A device polled over SNMP: every interface's load, errors and status, and a chart per interface. */
export function SNMPDevicePage() {
  const { id = "" } = useParams()
  const { search } = useLocation()
  const query = useQuery({
    queryKey: ["snmp-device", id],
    queryFn: ({ signal }) => fetchSNMPDevice(id, signal),
    refetchInterval: 30_000,
  })
  const [picked, setPicked] = useState<number | null>(null)
  usePageSubject(query.data?.source.name)
  if (query.isPending) {
    return (
      <Page>
        <SectionSkeleton rows={6} />
      </Page>
    )
  }
  if (query.isError) {
    return (
      <Page>
        <QueryError title="Couldn't load the SNMP device" error={query.error} />
      </Page>
    )
  }
  const d = query.data
  const h = d.source.health
  const diagnosis = diagnosisOf(h)
  // The busiest interface unless one was picked.
  const busiest = [...d.interfaces].sort(
    (a, b) => (b.now ? b.now.inBps + b.now.outBps : -1) - (a.now ? a.now.inBps + a.now.outBps : -1),
  )[0]
  const shown = d.interfaces.find((i) => i.ifIndex === picked) ?? busiest
  const tabs: DetailTab[] = [{ id: "health", label: "Health", content: <HealthCard device={d} /> }]
  if (d.wifi.length > 0) {
    tabs.push({
      id: "wifi",
      label: "Wi-Fi clients",
      count: formatNumber(d.wifi.length),
      content: <WifiCard device={d} now={query.dataUpdatedAt} />,
    })
  }
  tabs.push({
    id: "interfaces",
    label: "Interfaces",
    count: formatNumber(d.interfaces.length),
    content: (
      <>
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-1.5">
              Interfaces
              <InfoHint title="Interfaces">
                Each interface's latest minute, how full it is against its speed, and the last hour's errors and
                discards.
              </InfoHint>
            </CardTitle>
            <CardDescription>Pick one to chart it.</CardDescription>
          </CardHeader>
          <CardContent>
            {d.interfaces.length === 0 ? (
              <p className="text-sm text-muted-foreground">No interfaces yet: they appear after the first poll.</p>
            ) : (
              <ResponsiveTable
                label="Interfaces"
                rows={d.interfaces}
                rowKey={(i) => String(i.ifIndex)}
                columns={[
                  {
                    id: "interface",
                    header: "Interface",
                    className: "max-w-64",
                    cell: (i) => (
                      <>
                        <span className="block truncate font-mono text-ident">{i.name || `#${i.ifIndex}`}</span>
                        {i.alias && <span className="block truncate text-xs text-muted-foreground">{i.alias}</span>}
                      </>
                    ),
                    phone: {
                      slot: "title",
                      cell: (i) => (
                        <>
                          <span className="font-mono text-ident">{i.name || `#${i.ifIndex}`}</span>
                          {i.alias && <span className="font-normal text-muted-foreground"> {i.alias}</span>}
                        </>
                      ),
                    },
                  },
                  {
                    id: "status",
                    header: "Status",
                    cell: (i) => <Status tone={interfaceTone(i)} label={i.up ? "Up" : "Down"} />,
                    phone: { slot: "detail", cell: (i) => (i.up ? "Up" : "Down") },
                  },
                  {
                    id: "speed",
                    header: "Speed",
                    numeric: true,
                    cell: (i) => (i.speed ? formatBitsPerSecond(i.speed) : "–"),
                    phone: { slot: "detail", cell: (i) => (i.speed ? formatBitsPerSecond(i.speed) : null) },
                  },
                  {
                    id: "in",
                    header: "In",
                    numeric: true,
                    cell: (i) => (i.now ? formatBitsPerSecond(i.now.inBps) : "–"),
                    phone: { slot: "value", cell: (i) => (i.now ? <span>↓ {formatBitsPerSecond(i.now.inBps)}</span> : "–") },
                  },
                  {
                    id: "out",
                    header: "Out",
                    numeric: true,
                    cell: (i) => (i.now ? formatBitsPerSecond(i.now.outBps) : "–"),
                    phone: { slot: "value", cell: (i) => i.now && <span>↑ {formatBitsPerSecond(i.now.outBps)}</span> },
                  },
                  {
                    id: "used",
                    header: "Used",
                    numeric: true,
                    td: (i) => {
                      const u = utilisation(i)
                      return { className: u !== undefined && u > 0.8 ? "text-warning-foreground" : undefined }
                    },
                    cell: (i) => {
                      const u = utilisation(i)
                      return u === undefined ? "–" : `${(u * 100).toFixed(u < 0.1 ? 1 : 0)} %`
                    },
                    phone: {
                      slot: "detail",
                      cell: (i) => {
                        const u = utilisation(i)
                        return u !== undefined && `${(u * 100).toFixed(u < 0.1 ? 1 : 0)} % used`
                      },
                    },
                  },
                  {
                    id: "problems",
                    header: "Errors · discards",
                    numeric: true,
                    td: (i) => ({ className: i.now && i.now.hourErrors + i.now.hourDiscards > 0 ? "text-warning-foreground" : undefined }),
                    cell: (i) => (i.now ? `${formatNumber(i.now.hourErrors)} · ${formatNumber(i.now.hourDiscards)}` : "–"),
                    phone: {
                      slot: "detail",
                      cell: (i) => i.now && `${formatNumber(i.now.hourErrors)} errors · ${formatNumber(i.now.hourDiscards)} discards`,
                    },
                  },
                ]}
                open={(i) => ({ onOpen: () => setPicked(i.ifIndex), pressed: shown?.ifIndex === i.ifIndex })}
                listClassName={(i) => (shown?.ifIndex === i.ifIndex ? "bg-muted/60" : undefined)}
                // A click on an interface's row shows its traffic below the table.
                desktopRow={(i, cells) => (
                  <TableRow onClick={() => setPicked(i.ifIndex)} className="cursor-pointer" data-state={shown?.ifIndex === i.ifIndex ? "selected" : undefined}>
                    {cells}
                  </TableRow>
                )}
              />
            )}
          </CardContent>
        </Card>
        {shown && <InterfaceChart id={d.source.id} iface={shown} subject={deviceSubject(d)} />}
      </>
    ),
  })
  return (
    <Page
      subject={d.source.name}
      actions={
        <Button asChild size="sm" variant="outline">
          <Link to={sourcesLink("snmp", d.source.id)}>Its settings</Link>
        </Button>
      }
      facts={
        <>
          <NamedStatus status={d.source.enabled ? sourceStatus[h.state] : "off"} />
          <span className="font-mono text-ident">{d.address}</span>
          {d.exporter && (
            <span>
              The Exporter{" "}
              <Link to={{ pathname: "/sources", search }} className="font-mono underline underline-offset-4">
                {d.exporter}
              </Link>
            </span>
          )}
          {h.lastSuccess && (
            <span>
              Polled <TimeAgo iso={h.lastSuccess} now={query.dataUpdatedAt} />
            </span>
          )}
          {h.state === "failing" && diagnosis && <Diagnosis compact diagnosis={diagnosis} className="text-destructive" />}
        </>
      }
    >
      <DetailTabs label={`${d.source.name}: sections`} tabs={tabs} />
    </Page>
  )
}

/** A chart window on a device opens Flows from its Exporter and the log lines from its address. */
const deviceSubject = (d: SNMPDevice): WindowSubject => ({ kind: "exporter", exporter: d.exporter, address: d.address })

function InterfaceChart({ id, iface, subject }: { id: string; iface: SNMPInterface; subject: WindowSubject }) {
  const { range } = useTimeRange()
  const query = useQuery({
    queryKey: ["interface-series", id, iface.ifIndex, range.value],
    queryFn: ({ signal }) => fetchInterfaceSeries(id, iface.ifIndex, resolveRange(range), signal),
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
  return (
    <Card refreshing={query.isPlaceholderData}>
      <CardHeader>
        <CardTitle>
          <span className="font-mono text-ident">{iface.name || `#${iface.ifIndex}`}</span>
          {iface.alias && <span className="text-muted-foreground"> · {iface.alias}</span>}
        </CardTitle>
        <CardDescription>Traffic in and out, from its counters, {range.phrase}.</CardDescription>
      </CardHeader>
      <CardContent>
        {query.isPending ? (
          <Skeleton className="h-72 w-full" />
        ) : query.isError ? (
          <QueryError title="Couldn't load its counters" error={query.error} />
        ) : (
          <TrafficChart
            points={query.data.points.map((p) => ({
              t: p.t,
              inBps: p.inBps,
              outBps: p.outBps,
            }))}
            series={series}
            stepSeconds={query.data.stepSeconds}
            rangeMs={range.ms}
            incompleteFrom={query.dataUpdatedAt - 60_000}
            noun="counters"
            restarts={query.data.restarts}
            selectable={{ subject }}
          />
        )}
      </CardContent>
    </Card>
  )
}

/** How long a device has been up: "23 days", "5 h", "12 min". */
function formatUptime(seconds: number) {
  if (seconds >= 2 * 86400) return `${Math.floor(seconds / 86400)} days`
  if (seconds >= 2 * 3600) return `${Math.floor(seconds / 3600)} h`
  return `${Math.max(1, Math.floor(seconds / 60))} min`
}

const sensorUnits: Record<string, { unit: string; digits: number }> = {
  temperature: { unit: "°C", digits: 0 },
  voltage: { unit: "V", digits: 1 },
  current: { unit: "A", digits: 1 },
  power: { unit: "W", digits: 1 },
  fan: { unit: "rpm", digits: 0 },
}

const kindOrder = Object.keys(sensorUnits)

/** A sensor's name as MikroTik gives it, readable: "cpu-temperature" is "CPU temperature". */
function sensorLabel(name: string) {
  const words = name.replace(/([a-z])(\d+)/gi, "$1 $2").split("-")
  const text = words.map((w) => (/^(cpu|psu|poe|sfp)$/i.test(w) ? w.toUpperCase() : w)).join(" ")
  return text.charAt(0).toUpperCase() + text.slice(1)
}

/** The sensors among a device's readings, by kind then name. */
function sensors(metrics: HealthMetrics) {
  return Object.keys(metrics)
    .filter((k) => k.includes(":"))
    .map((k) => {
      const [kind, name] = [k.slice(0, k.indexOf(":")), k.slice(k.indexOf(":") + 1)]
      return { key: k, kind, name, value: metrics[k] }
    })
    .filter((s) => s.kind in sensorUnits)
    .sort((a, b) => kindOrder.indexOf(a.kind) - kindOrder.indexOf(b.kind) || a.name.localeCompare(b.name))
}

const percentFormat = (v: number) => `${v.toFixed(0)} %`

/** Device Health: the latest readings, and CPU, memory and temperatures over the range with restarts marked. */
function HealthCard({ device }: { device: SNMPDevice }) {
  const { range } = useTimeRange()
  const query = useQuery({
    queryKey: ["device-health", device.source.id, range.value],
    queryFn: ({ signal }) => fetchDeviceHealth(device.source.id, resolveRange(range), signal),
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
  const m = device.health?.metrics
  const restarts = query.data?.restarts ?? []
  const temps = m ? sensors(m).filter((s) => s.kind === "temperature") : []
  const usage = (query.data?.points ?? [])
    .filter((p) => p.metrics.cpu !== undefined || p.metrics.memory_total)
    .map((p) => ({
      t: p.t,
      cpu: p.metrics.cpu ?? 0,
      memory: p.metrics.memory_total ? (100 * (p.metrics.memory_used ?? 0)) / p.metrics.memory_total : 0,
    }))
  const tempSeries = temps.map((s, i) => ({
    key: `t${i}`,
    label: sensorLabel(s.name),
    color: `var(--chart-${(i % 5) + 1})`,
  }))
  const tempPoints = (query.data?.points ?? [])
    .filter((p) => temps.every((s) => p.metrics[s.key] !== undefined))
    .map((p) => ({
      t: p.t,
      ...Object.fromEntries(temps.map((s, i) => [`t${i}`, p.metrics[s.key]])),
    }))
  const rangeMs = range.ms
  return (
    <Card refreshing={query.isPlaceholderData}>
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2">
          Health
          <InfoHint title="Health">
            Uptime, CPU and memory from HOST-RESOURCES-MIB, and on MikroTik its sensors and Wi-Fi clients.
          </InfoHint>
          {restarts.length > 0 && (
            <Badge variant="warning">
              Restarted {restarts.length === 1 ? "" : `${restarts.length} times `}
              {range.window ? "in " : "in the "}
              {range.phrase}
            </Badge>
          )}
        </CardTitle>
        <CardDescription>What the device reports about itself each minute.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-6">
        {!m ? (
          <p className="text-sm text-muted-foreground">No readings yet: they appear after the first poll.</p>
        ) : (
          <StatGrid className="sm:grid-cols-3 lg:grid-cols-6">
            {m.uptime !== undefined && (
              <Stat
                label="Up for"
                value={formatUptime(m.uptime)}
                footer={
                  device.health?.boot && (
                    <span className="text-muted-foreground">since {formatDateTime(device.health.boot)}</span>
                  )
                }
              />
            )}
            {m.cpu !== undefined && <Stat label="CPU" value={percentFormat(m.cpu)} />}
            {m.memory_total ? (
              <Stat
                label="Memory"
                value={percentFormat((100 * (m.memory_used ?? 0)) / m.memory_total)}
                footer={
                  <span className="text-muted-foreground">
                    {formatBytes(m.memory_used ?? 0)} of {formatBytes(m.memory_total)}
                  </span>
                }
              />
            ) : null}
            {sensors(m).map((s) => (
              <Stat
                key={s.key}
                label={sensorLabel(s.name)}
                value={`${s.value.toFixed(sensorUnits[s.kind].digits)} ${sensorUnits[s.kind].unit}`}
              />
            ))}
            {m.wifi_clients !== undefined && <Stat label="Wi-Fi clients" value={formatNumber(m.wifi_clients)} />}
          </StatGrid>
        )}
        {m && m.cpu === undefined && !m.memory_total && (
          <p className="text-sm text-muted-foreground">
            This device doesn't report CPU or memory over SNMP (no HOST-RESOURCES-MIB), so only its uptime and restarts
            are shown.
          </p>
        )}
        {query.isError && <QueryError title="Couldn't load its health" error={query.error} />}
        {usage.length > 0 && (
          <div className="flex flex-col gap-2">
            <h3 className="text-sm font-medium">CPU and memory</h3>
            <TrafficChart
              points={usage}
              series={[
                { key: "cpu", label: "CPU", color: "var(--chart-4)" },
                { key: "memory", label: "Memory", color: "var(--chart-7)" },
              ]}
              stepSeconds={query.data!.stepSeconds}
              rangeMs={rangeMs}
              incompleteFrom={Infinity}
              format={percentFormat}
              noun="readings"
              note={false}
              restarts={restarts}
              selectable={{ subject: deviceSubject(device) }}
            />
          </div>
        )}
        {tempPoints.length > 0 && (
          <div className="flex flex-col gap-2">
            <h3 className="text-sm font-medium">Temperatures</h3>
            <TrafficChart
              points={tempPoints as ({ t: string } & Record<string, number>)[]}
              series={tempSeries}
              stepSeconds={query.data!.stepSeconds}
              rangeMs={rangeMs}
              incompleteFrom={Infinity}
              format={(v) => `${v.toFixed(0)} °C`}
              noun="readings"
              note={false}
              restarts={restarts}
              selectable={{ subject: deviceSubject(device) }}
            />
          </div>
        )}
      </CardContent>
    </Card>
  )
}

/** How good a Wi-Fi signal is, by the usual rule of thumb. */
function signalQuality(dbm: number) {
  if (dbm >= -60) return { text: "Good", className: "" }
  if (dbm >= -70) return { text: "Fair", className: "" }
  return { text: "Weak", className: "text-warning-foreground" }
}

/** The stations registered to the device's Wi-Fi interfaces, as last polled. */
function WifiCard({ device, now }: { device: SNMPDevice; now: number }) {
  const { search } = useLocation()
  return (
    <Card>
      <CardHeader>
        <CardTitle>Wi-Fi clients</CardTitle>
        <CardDescription>
          Stations on its wireless interfaces at the last poll, strongest first. Under −70 dBm is weak.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <ResponsiveTable
          label="Wi-Fi clients"
          rows={device.wifi}
          rowKey={(c) => `${c.mac}/${c.ifIndex}`}
          columns={[
            {
              id: "device",
              header: "Device",
              cell: (c) => <RowTitleLink className="font-mono text-ident">{c.mac}</RowTitleLink>,
              phone: { slot: "title", cell: (c) => <span className="font-mono text-ident">{c.mac}</span> },
            },
            {
              id: "interface",
              header: "Interface",
              className: "font-mono text-ident",
              cell: (c) => c.interface || `#${c.ifIndex}`,
              phone: { slot: "detail", cell: (c) => c.interface || `#${c.ifIndex}` },
            },
            {
              id: "rates",
              header: "Rates",
              desktop: false,
              cell: (c) => `↓ ${formatBitsPerSecond(c.txRate)} ↑ ${formatBitsPerSecond(c.rxRate)}`,
              phone: "detail",
            },
            {
              id: "signal",
              header: "Signal",
              numeric: true,
              td: (c) => ({ className: signalQuality(c.signal).className }),
              cell: (c) => `${c.signal} dBm · ${signalQuality(c.signal).text}`,
              phone: {
                slot: "value",
                cell: (c) => (
                  <span className={signalQuality(c.signal).className}>
                    {c.signal} dBm · {signalQuality(c.signal).text}
                  </span>
                ),
              },
            },
            { id: "to", header: "Rate to it", numeric: true, cell: (c) => formatBitsPerSecond(c.txRate), phone: "hidden" },
            { id: "from", header: "Rate from it", numeric: true, cell: (c) => formatBitsPerSecond(c.rxRate), phone: "hidden" },
            { id: "connected", header: "Connected", numeric: true, cell: (c) => formatUptime(c.connectedSeconds), phone: "detail" },
          ]}
          open={(c) => ({ to: `/devices/${encodeURIComponent(c.mac)}` + search })}
        />
        <p className="mt-2 text-xs text-muted-foreground">
          Polled <TimeAgo iso={device.wifi[0].seen} now={now} />.
        </p>
      </CardContent>
    </Card>
  )
}
