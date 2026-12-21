import { useQuery } from "@tanstack/react-query"
import { AlertTriangle } from "lucide-react"
import type { ReactNode } from "react"
import { Link, useLocation, useParams } from "react-router"

import { DetailTabs, type DetailTab } from "@/components/detail-tabs"
import { LocalHostName, NamedHost, NamedRemote, PlainAddress, RemoteName } from "@/components/named"
import { Page, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Stat, StatGrid } from "@/components/stat"
import { TrafficChart, type TrafficSeries } from "@/components/traffic-chart"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"
import { ResponsiveTable } from "@/components/responsive-table"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { fetchDNSServers, type DNSClient, type DNSName, type DNSServer, type DNSSummary } from "@/lib/api"
import { dnsColors } from "@/lib/chart-colors"
import { sourcesLink } from "@/lib/sources"
import { formatDateTime, formatNumber } from "@/lib/format"
import { localHostPath } from "@/lib/hosts"
import { useLocalNames } from "@/lib/names"
import { pivotSearch } from "@/lib/tabs"
import { usePageSubject } from "@/hooks/use-page-subject"
import { useDNS } from "@/lib/dns"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"
import type { WindowSubject } from "@/lib/window-pivots"

const series: TrafficSeries<"queries" | "blocked">[] = [
  { key: "queries", label: "Lookups", color: dnsColors.lookups },
  { key: "blocked", label: "Blocked", color: dnsColors.blocked },
]

const perMinute = (v: number) => `${v < 10 ? v.toFixed(1) : formatNumber(Math.round(v))}/min`

/** An upstream's host: "https://dns10.quad9.net:443/dns-query" reads "dns10.quad9.net". */
function upstreamHost(u: string) {
  try {
    return new URL(u.includes("://") ? u : `dns://${u}`).hostname || u
  } catch {
    return u
  }
}

/** The share of lookups blocked, as a percentage. */
function blockRate(s: DNSSummary) {
  return s.queries === 0 ? "–" : `${((100 * s.blocked) / s.queries).toFixed(1)} %`
}

/** What a DNS view says when there is nothing to show: no source, or nothing yet. */
function DNSOff() {
  return (
    <p className="text-sm text-muted-foreground">
      DNS collection is off. Add AdGuard Home on the{" "}
      <Link to={sourcesLink("adguard", "new")} className="underline underline-offset-4">
        Sources
      </Link>{" "}
      page to see which names are looked up and which are blocked.
    </p>
  )
}

/** The totals; oneHost leaves out how many Local Hosts asked, always one on a host's page. */
function Totals({ s, oneHost = false }: { s: DNSSummary; oneHost?: boolean }) {
  return (
    <StatGrid className={oneHost ? "sm:grid-cols-3" : undefined}>
      <Stat label="Lookups" value={formatNumber(s.queries)} />
      <Stat label="Blocked" value={formatNumber(s.blocked)} />
      <Stat label="Block rate" value={blockRate(s)} />
      {!oneHost && <Stat label="Local Hosts asking" value={formatNumber(s.clients)} />}
    </StatGrid>
  )
}

/** The chart; the last 15 s before fetched may still change, as sources are polled every 15 s. */
function Chart({ s, fetched, subject }: { s: DNSSummary; fetched: number; subject: WindowSubject }) {
  const { range } = useTimeRange()
  return (
    <TrafficChart
      points={s.points}
      series={series}
      stepSeconds={s.stepSeconds}
      rangeMs={range.ms}
      incompleteFrom={fetched - 15_000}
      format={perMinute}
      noun="lookups"
      selectable={{ subject }}
    />
  )
}

/** Names with their lookups; each opens its domain page. */
function NameTable({
  label,
  names,
  empty,
  blockedColumn = true,
  hostsColumn = true,
}: {
  label: string
  names: DNSName[]
  empty: string
  blockedColumn?: boolean
  hostsColumn?: boolean
}) {
  const { search } = useLocation()
  if (names.length === 0) return <p className="text-sm text-muted-foreground">{empty}</p>
  return (
    <ResponsiveTable
      label={label}
      rows={names}
      rowKey={(n) => n.name}
      listRow={(n) => ({
        title: <span className="font-mono text-ident">{n.name}</span>,
        value: formatNumber(n.queries),
        detail:
          [blockedColumn && `${formatNumber(n.blocked)} blocked`, hostsColumn && `${formatNumber(n.clients)} Local Hosts`]
            .filter(Boolean)
            .join(" · ") || undefined,
        to: `/dns/${encodeURIComponent(n.name)}` + search,
      })}
      head={
        <TableRow>
          <TableHead>Name</TableHead>
          <TableHead className="text-right">Lookups</TableHead>
          {blockedColumn && <TableHead className="text-right">Blocked</TableHead>}
          {hostsColumn && <TableHead className="text-right">Local Hosts</TableHead>}
        </TableRow>
      }
    >
      {names.map((n) => (
        <TableRow key={n.name}>
          <TableCell className="max-w-72">
            <Link
              to={{
                pathname: `/dns/${encodeURIComponent(n.name)}`,
                search,
              }}
              className="block truncate font-mono text-ident underline-offset-4 hover:underline"
              title={`${n.name}, last looked up ${formatDateTime(n.last)}`}
            >
              {n.name}
            </Link>
          </TableCell>
          <TableCell className="text-right tabular-nums">{formatNumber(n.queries)}</TableCell>
          {blockedColumn && <TableCell className="text-right tabular-nums">{formatNumber(n.blocked)}</TableCell>}
          {hostsColumn && <TableCell className="text-right tabular-nums">{formatNumber(n.clients)}</TableCell>}
        </TableRow>
      ))}

    </ResponsiveTable>
  )
}

function ClientTable({ clients }: { clients: DNSClient[] }) {
  const { search } = useLocation()
  const names = useLocalNames(clients.map((c) => c.client))
  if (clients.length === 0) return <p className="text-sm text-muted-foreground">No lookups in this time range.</p>
  return (
    <ResponsiveTable
      label="Local Hosts"
      rows={clients}
      rowKey={(c) => c.client}
      listRow={(c) => ({
        title: <LocalHostName address={c.client} />,
        value: formatNumber(c.queries),
        detail: [
          `${formatNumber(c.blocked)} blocked`,
          c.clientName && !names[c.client]?.name && `AdGuard Home: ${c.clientName}`,
        ]
          .filter(Boolean)
          .join(" · "),
        to: localHostPath(c.client, names[c.client]?.device?.mac) + pivotSearch(search),
      })}
      head={
        <TableRow>
          <TableHead>Local Host</TableHead>
          <TableHead className="text-right">Lookups</TableHead>
          <TableHead className="text-right">Blocked</TableHead>
        </TableRow>
      }
    >
      {clients.map((c) => (
        <TableRow key={c.client}>
          <TableCell className="max-w-64">
            <NamedHost address={c.client} />
            {c.clientName && !names[c.client]?.name && (
              <span className="block truncate text-xs text-muted-foreground">AdGuard Home: {c.clientName}</span>
            )}
          </TableCell>
          <TableCell className="text-right tabular-nums">{formatNumber(c.queries)}</TableCell>
          <TableCell className="text-right tabular-nums">{formatNumber(c.blocked)}</TableCell>
        </TableRow>
      ))}

    </ResponsiveTable>
  )
}

/** A dashboard tile: a titled card around one table. */
function Tile({
  title,
  description,
  children,
  action,
}: {
  title: string
  description: string
  children: ReactNode
  action?: ReactNode
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
        <CardDescription>{description}</CardDescription>
        {action && <CardAction>{action}</CardAction>}
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  )
}

/** Retention note: DNS Queries are kept for days, so long ranges start where they do. */
function SinceNote({ s }: { s: DNSSummary }) {
  if (!s.since || new Date(s.since) <= new Date(s.from)) return null
  return (
    <p className="text-xs text-muted-foreground">
      DNS Queries are kept from {formatDateTime(s.since)}; the range starts earlier.
    </p>
  )
}

/** The whole network's lookups. */
export function DNSPage() {
  const query = useDNS({})
  const { range } = useTimeRange()
  if (query.isPending) {
    return (
      <Page>
        <Skeleton className="h-96 w-full" />
      </Page>
    )
  }
  if (query.isError) {
    return (
      <Page>
        <QueryError title="Couldn't load DNS" error={query.error} />
      </Page>
    )
  }
  const s = query.data.result
  if (query.data.dnsSources === 0 && s.queries === 0) {
    return (
      <Page>
        <Card>
          <CardContent>
            <DNSOff />
          </CardContent>
        </Card>
      </Page>
    )
  }
  return (
    <Page refreshing={query.isPlaceholderData}>
      <Card>
        <CardHeader>
          <CardTitle>Lookups</CardTitle>
          <CardDescription>
            Every DNS lookup your DNS sources logged, {range.phrase}, and how many were blocked.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <Totals s={s} />
          <Chart s={s} fetched={query.dataUpdatedAt} subject={{ kind: "all" }} />
          <SinceNote s={s} />
        </CardContent>
      </Card>
      <div className="grid items-start gap-6 lg:grid-cols-2">
        <Tile title="Top domains" description="The most looked-up Registrable Domains.">
          <NameTable label="Top domains" names={s.topNames} empty="No lookups in this time range." />
        </Tile>
        <Tile title="Top blocked" description="The Registrable Domains blocked most often.">
          <NameTable label="Top blocked" names={s.topBlocked} empty="Nothing was blocked in this time range." blockedColumn={false} />
        </Tile>
        <Tile title="Who asks" description="The Local Hosts making the most lookups.">
          <ClientTable clients={s.topClients} />
        </Tile>
        <Tile
          title="Upstreams"
          description="How fast the DNS server's upstreams answered the lookups it didn't answer from its cache."
        >
          {s.upstreams.length === 0 ? (
            <p className="text-sm text-muted-foreground">No lookups went upstream in this time range.</p>
          ) : (
            <ResponsiveTable
              label="Upstreams"
              rows={s.upstreams}
              rowKey={(u) => u.upstream}
              listRow={(u) => ({
                title: <span className="font-mono text-ident">{upstreamHost(u.upstream)}</span>,
                value: `${u.avgMs.toFixed(1)} ms`,
                detail: `${formatNumber(u.queries)} lookups · 95th percentile ${u.p95Ms.toFixed(1)} ms`,
              })}
              head={
                <TableRow>
                  <TableHead>Upstream</TableHead>
                  <TableHead className="text-right">Lookups</TableHead>
                  <TableHead className="text-right">Average</TableHead>
                  <TableHead className="text-right">95th percentile</TableHead>
                </TableRow>
              }
            >
              {s.upstreams.map((u) => (
                <TableRow key={u.upstream}>
                  <TableCell className="max-w-56 truncate font-mono text-ident" title={u.upstream}>
                    {upstreamHost(u.upstream)}
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{formatNumber(u.queries)}</TableCell>
                  <TableCell className="text-right tabular-nums">{u.avgMs.toFixed(1)} ms</TableCell>
                  <TableCell className="text-right tabular-nums">{u.p95Ms.toFixed(1)} ms</TableCell>
                </TableRow>
              ))}

            </ResponsiveTable>
          )}
        </Tile>
      </div>
    </Page>
  )
}

/** One name and the names under it: who looked it up, what it answered, and its traffic. */
export function DNSDomainPage() {
  const { domain = "" } = useParams()
  usePageSubject(domain)
  const { search } = useLocation()
  const query = useDNS({ domain })
  const { range } = useTimeRange()
  const explorer = new URLSearchParams(search)
  explorer.set("domain", domain)
  const r = query.data?.result
  const answers = r?.answers ?? []
  const tabs: DetailTab[] = r
    ? [
        {
          id: "activity",
          label: "Activity",
          content: (
            <Card>
              <CardContent className="flex flex-col gap-4">
                <Totals s={r} />
                <Chart s={r} fetched={query.dataUpdatedAt} subject={{ kind: "domain", domain }} />
                <SinceNote s={r} />
              </CardContent>
            </Card>
          ),
        },
        {
          id: "names",
          label: "Names",
          count: formatNumber(r.topNames.length),
          content: (
            <Tile title="Names" description="The full names looked up.">
              <NameTable label="Names" names={r.topNames} empty="Not looked up in this time range." />
            </Tile>
          ),
        },
        {
          id: "who-looked-it-up",
          label: "Who looked it up",
          count: formatNumber(r.topClients.length),
          content: (
            <Tile title="Who looked it up" description="The Local Hosts that asked.">
              <ClientTable clients={r.topClients} />
            </Tile>
          ),
        },
        {
          id: "answers",
          label: "Answers",
          count: formatNumber(answers.length),
          content: (
            <Tile title="Answers" description="The addresses it was answered with, when not blocked.">
              {answers.length === 0 ? (
                <p className="text-sm text-muted-foreground">No addresses in this time range.</p>
              ) : (
                <ResponsiveTable
                  label="Answers"
                  rows={answers}
                  rowKey={(a) => a.address}
                  listRow={(a) => ({
                    title: <RemoteName address={a.address} />,
                    value: formatNumber(a.queries),
                    detail: (
                      <>
                        <PlainAddress value={a.address} /> · last <TimeAgo iso={a.last} now={query.dataUpdatedAt} />
                      </>
                    ),
                    to: `/remote/${a.address}` + pivotSearch(search),
                  })}
                  head={
                    <TableRow>
                      <TableHead>Address</TableHead>
                      <TableHead className="text-right">Lookups</TableHead>
                      <TableHead>Last</TableHead>
                    </TableRow>
                  }
                >
                  {answers.map((a) => (
                    <TableRow key={a.address}>
                      <TableCell>
                        <NamedRemote address={a.address} />
                      </TableCell>
                      <TableCell className="text-right tabular-nums">{formatNumber(a.queries)}</TableCell>
                      <TableCell>
                        <TimeAgo iso={a.last} now={query.dataUpdatedAt} />
                      </TableCell>
                    </TableRow>
                  ))}

                </ResponsiveTable>
              )}
            </Tile>
          ),
        },
      ]
    : []
  return (
    <Page
      subject={domain}
      refreshing={query.isPlaceholderData}
      actions={
        <Button asChild size="sm" variant="outline">
          <Link to={{ pathname: "/flows", search: `?${explorer}` }}>Its traffic in the Flow Explorer</Link>
        </Button>
      }
      facts={
        query.isSuccess && (
          <>
            <span>
              {formatNumber(query.data.result.queries)} lookups of it and the names under it, {range.phrase}
            </span>
            <span>{formatNumber(query.data.result.blocked)} blocked</span>
          </>
        )
      }
    >
      {query.isPending ? (
        <SectionSkeleton rows={4} />
      ) : query.isError ? (
        <QueryError title={`Couldn't load ${domain}`} error={query.error} />
      ) : (
        <DetailTabs label={`${domain}: sections`} tabs={tabs} />
      )}
    </Page>
  )
}

const serverKinds: Record<DNSServer["kind"], string> = { source: "AdGuard Home", exporter: "Exporter", other: "Other" }

/** The DNS servers a Local Host or Device sent to, from raw Flows; "other" ones bypass AdGuard Home. */
function DNSServers({ host }: { host: string }) {
  const { range } = useTimeRange()
  const query = useQuery({
    queryKey: ["dns-servers", host, range.value],
    queryFn: ({ signal }) => fetchDNSServers(host, resolveRange(range), signal),
    refetchInterval: pollEvery(range, 60_000),
  })
  const servers = query.data?.servers ?? []
  if (servers.length === 0) return null
  const others = servers.filter((s) => s.kind === "other")
  return (
    <div className="flex flex-col gap-2">
      <h3 className="text-sm font-medium">DNS servers</h3>
      {others.length > 0 && query.data!.dnsSources > 0 && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertDescription>
            It also sent DNS to {others.length === 1 ? "a server" : `${others.length} servers`} other than AdGuard Home. Those
            lookups aren't in AdGuard Home's log, so they're missing above and their traffic has no domain.
          </AlertDescription>
        </Alert>
      )}
      <ResponsiveTable
        label="DNS servers"
        rows={servers}
        rowKey={(s) => `${s.server}/${s.port}`}
        listRow={(s) => ({
          title: <span className="font-mono text-ident">{s.server}</span>,
          value: serverKinds[s.kind],
          detail: `${s.port === 853 ? "DNS over TLS" : "DNS"} · ${formatNumber(s.flows)} Flows`,
        })}
        head={
          <TableRow>
            <TableHead>Server</TableHead>
            <TableHead>Protocol</TableHead>
            <TableHead className="text-right">Flows</TableHead>
            <TableHead>Is</TableHead>
          </TableRow>
        }
      >
        {servers.map((s) => (
          <TableRow key={`${s.server}/${s.port}`}>
            <TableCell className="font-mono text-ident" title={`Last ${formatDateTime(s.last)}`}>
              {s.server}
            </TableCell>
            <TableCell>{s.port === 853 ? "DNS over TLS" : "DNS"}</TableCell>
            <TableCell className="text-right tabular-nums">{formatNumber(s.flows)}</TableCell>
            <TableCell>
              <Badge variant="secondary">{serverKinds[s.kind]}</Badge>
            </TableCell>
          </TableRow>
        ))}

      </ResponsiveTable>
    </div>
  )
}

/** A Local Host's lookups, on its page. Hidden when DNS collection is off and it has none. */
export function HostDNSCard({ host }: { host: string }) {
  const query = useDNS({ host })
  const { search } = useLocation()
  if (!query.data || (query.data.dnsSources === 0 && query.data.result.queries === 0)) return null
  const s = query.data.result
  return (
    <Card refreshing={query.isPlaceholderData}>
      <CardHeader>
        <CardTitle>DNS</CardTitle>
        <CardDescription>What it looked up, and what was blocked.</CardDescription>
        <CardAction>
          <Link to={{ pathname: "/dns", search }} className="text-sm underline-offset-4 hover:underline">
            All DNS
          </Link>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-6">
        <Totals s={s} oneHost />
        <div className="grid items-start gap-6 lg:grid-cols-2">
          <div className="flex flex-col gap-2">
            <h3 className="text-sm font-medium">Top domains</h3>
            <NameTable label="Top domains" names={s.topNames.slice(0, 8)} empty="No lookups in this time range." hostsColumn={false} />
          </div>
          <div className="flex flex-col gap-2">
            <h3 className="text-sm font-medium">Top blocked</h3>
            <NameTable
              label="Top blocked"
              names={s.topBlocked.slice(0, 8)}
              empty="Nothing was blocked."
              blockedColumn={false}
              hostsColumn={false}
            />
          </div>
        </div>
        <DNSServers host={host} />
      </CardContent>
    </Card>
  )
}
