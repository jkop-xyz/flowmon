import { useQuery } from "@tanstack/react-query"
import { ScrollText } from "lucide-react"
import { Link, useLocation } from "react-router"

import { InfoHint } from "@/components/info-hint"
import { NamedHost } from "@/components/named"
import { SeverityBadge } from "@/components/log-table"
import { QueryError, SectionSkeleton } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { useCan } from "@/hooks/use-can"
import { ApiError } from "@/lib/api"
import { formatNumber } from "@/lib/format"
import { flowLogQuery, logsWith } from "@/lib/log-links"
import { fetchLogCount, fetchLogs, formatLogTime, lineOrigin, logsApi } from "@/lib/logs"
import { resolveRange, useTimeRange, windowSearch } from "@/lib/time-range"

/** The newest Log Lines from a Device, with a way into the Logs page filtered to it. Shown only to people who can read logs. */
export function DeviceLogsCard({ mac }: { mac: string }) {
  const allowed = useCan("logs:read")
  const { range } = useTimeRange()
  const { search } = useLocation()
  const query = useQuery({
    queryKey: ["device-logs", mac, range.value],
    queryFn: ({ signal }) => {
      const w = resolveRange(range)
      const q = new URLSearchParams({ device: mac, from: w.from.toISOString(), to: w.to.toISOString() })
      return fetchLogs(logsApi, q, "", signal, 5)
    },
    enabled: allowed,
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  if (!allowed) return null
  // The Log Store being off is not this page's problem.
  if (query.error instanceof ApiError && query.error.status === 503) return null
  const lines = query.data?.lines ?? []
  return (
    <Card refreshing={query.isPlaceholderData}>
      <CardHeader>
        <CardTitle>Recent log lines</CardTitle>
        <CardDescription>The newest lines this Device sent, by its addresses or its name, {range.phrase}.</CardDescription>
        <CardAction>
          <Button asChild size="sm" variant="outline">
            <Link to={logsWith({ device: mac }, search)}>
              <ScrollText />
              Open in Logs
            </Link>
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        {query.isPending ? (
          <SectionSkeleton rows={3} />
        ) : query.isError ? (
          <QueryError title="Couldn't load log lines" error={query.error} />
        ) : lines.length === 0 ? (
          <p className="text-sm text-muted-foreground">No log lines from this Device {range.phrase}.</p>
        ) : (
          <ul className="flex flex-col gap-1.5">
            {lines.map((l, i) => (
              <li key={`${l.time}|${i}`} className="flex min-w-0 items-center gap-2 text-sm">
                <span className="shrink-0 font-mono text-xs tabular-nums text-muted-foreground">{formatLogTime(l.time, true)}</span>
                <SeverityBadge line={l} />
                <span className="hidden shrink-0 font-mono text-xs text-muted-foreground sm:inline">{lineOrigin(l)}</span>
                <span className="min-w-0 truncate font-mono text-xs" title={l.message}>
                  {l.message}
                </span>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}

/** How many Log Lines mention a Remote IP in the page's time range, with a link to them. Shown only to people who can read logs. */
export function RemoteIPLogsCard({ ip }: { ip: string }) {
  const allowed = useCan("logs:read")
  const { range } = useTimeRange()
  const { search } = useLocation()
  const count = useQuery({
    queryKey: ["log-count", "mention", ip, range.value],
    queryFn: ({ signal }) => {
      const w = resolveRange(range)
      return fetchLogCount(new URLSearchParams({ mention: ip, from: w.from.toISOString(), to: w.to.toISOString() }), signal)
    },
    enabled: allowed,
    refetchInterval: 60_000,
    placeholderData: (previous) => previous,
  })
  if (!allowed || count.isError) return null
  const n = count.data?.count
  const atLeast = count.data?.cutShort.includes("timeout") ? "at least " : ""
  const mentions =
    n === undefined ? "Counting" : `${atLeast}${formatNumber(n)} ${n === 1 && !atLeast ? "line mentions" : "lines mention"}`
  return (
    <Card refreshing={count.isPlaceholderData}>
      <CardHeader>
        <CardTitle className="flex items-center gap-1.5">
          Log lines
          <InfoHint title="Log lines">
            A line counts when this address is its sender, is in a field that holds an IP, or is in the message.
          </InfoHint>
        </CardTitle>
        <CardDescription>
          {mentions} this address, {range.phrase}.
        </CardDescription>
        {n !== undefined && n > 0 && (
          <CardAction>
            <Button asChild size="sm" variant="outline">
              <Link to={logsWith({ mention: ip }, search)}>
                <ScrollText />
                Open in Logs
              </Link>
            </Button>
          </CardAction>
        )}
      </CardHeader>
    </Card>
  )
}

/** "Log lines from this host at this time" on a Flow, when there are any. */
export function FlowLogLines({ localHost, start, end }: { localHost?: string; start: string; end: string }) {
  const allowed = useCan("logs:read")
  const query = localHost ? flowLogQuery(localHost, start, end) : undefined
  const count = useQuery({
    queryKey: ["log-count", "flow", localHost, start, end],
    queryFn: ({ signal }) => fetchLogCount(query!, signal),
    enabled: allowed && !!query,
    staleTime: 60_000,
    retry: false,
  })
  if (!allowed || !localHost || !count.data || count.data.count === 0) return null
  const n = count.data.count
  const atLeast = count.data.cutShort.includes("timeout") ? "at least " : ""
  const window = new URLSearchParams(windowSearch("", new Date(query!.get("from")!), new Date(query!.get("to")!)))
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3 text-sm">
      <span>
        <span className="font-medium">Log lines from this host at this time</span>
        <span className="text-muted-foreground">
          {" "}
          · {atLeast}{formatNumber(n)} from <NamedHost address={localHost} tight className="inline-flex" />
        </span>
      </span>
      <Button asChild size="sm" variant="outline">
        <Link to={logsWith({ address: localHost }, `?${window}`)}>
          <ScrollText />
          Open in Logs
        </Link>
      </Button>
    </div>
  )
}

