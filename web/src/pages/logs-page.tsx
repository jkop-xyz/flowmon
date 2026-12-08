import { useInfiniteQuery, useQuery } from "@tanstack/react-query"
import { ArrowUp, Plus, ScrollText } from "lucide-react"
import { useMemo, useRef } from "react"
import { Link, useSearchParams } from "react-router"

import { LogGroups } from "@/components/log-groups"
import { ActiveFilters, LogFilters } from "@/components/log-filters"
import { LogSessionSheet } from "@/components/log-session-sheet"
import { LogTable, type LineActions } from "@/components/log-table"
import { EmptyState, Page, QueryError, SectionSkeleton } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { useLogTail } from "@/hooks/use-log-tail"
import { useCan } from "@/hooks/use-can"
import { pendingCount } from "@/lib/log-tail"
import { formatDateTime, formatNumber } from "@/lib/format"
import { facetsOf, fetchLogFacets, fetchLogs, isFiltered, logQuery, parseLogView, withLogView, type Dimension, type LogCutShort, type LogView } from "@/lib/logs"
import { sourcesLink, useSources } from "@/lib/sources"
import { resolveRange, useTimeRange } from "@/lib/time-range"

/** The view, kept in the URL next to the time range, so a filtered view can be linked to and survives a reload. */
function useLogView() {
  const [params, setParams] = useSearchParams()
  const view = useMemo(() => parseLogView(params), [params])
  const setView = (next: LogView) => setParams((prev) => withLogView(prev, next), { replace: true })
  return { view, setView }
}

const senders = [
  ["OTLP", "Stalwart and anything with an OpenTelemetry log exporter."],
  ["Journal", "A Podman server's systemd journal, through systemd-journal-upload."],
  ["Syslog", "Routers and other devices, over UDP, TCP or TLS."],
]

/** Browse, search and follow Log Lines. */
export function LogsPage() {
  const { range } = useTimeRange()
  const { view, setView } = useLogView()
  const canAdd = useCan("sources:write")
  const sources = useSources()
  const sourceNames = useMemo(() => new Map((sources.data?.sources ?? []).map((s) => [s.id, s.name])), [sources.data])
  const hasLogSource = (sources.data?.sources ?? []).some((s) => sources.data?.kinds.find((k) => k.name === s.kind)?.category === "logs")
  const logKind = sources.data?.kinds.find((k) => k.category === "logs")
  const addLink = logKind ? sourcesLink(logKind.name) : "/sources"

  // Live tail has no time range: it shows what arrives now.
  const tailQuery = logQuery(view).toString()
  const { tail, connected, dispatch } = useLogTail(tailQuery)
  const tailing = tail.mode !== "off"

  // The time range is resolved when fetching; a preset's key stays put so polling doesn't refetch.
  const window = resolveRange(range)
  const filterQuery = logQuery(view, window)
  const searchKey = [range.value, tailQuery]
  const lines = useInfiniteQuery({
    queryKey: ["logs", "lines", ...searchKey],
    queryFn: ({ pageParam, signal }) => fetchLogs(filterQuery, pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    placeholderData: (previous) => previous,
    enabled: !tailing && !view.group,
  })
  const facets = useQuery({
    queryKey: ["logs", "facets", range.value, tailQuery],
    queryFn: ({ signal }) => fetchLogFacets(filterQuery, signal),
    placeholderData: (previous) => previous,
  })

  const apply = (next: LogView) => setView({ ...next, session: "" })
  const actions: LineActions = {
    filterDimension: (dim: Dimension, value) => apply({ ...view, [dim]: value }),
    filterField: (name, value) => {
      const f = `${name}=${value}`
      apply({ ...view, fields: view.fields.includes(f) ? view.fields : [...view.fields, f] })
    },
    filterTrace: (traceId) => apply({ ...view, trace: traceId }),
    showSession: (spanId) => setView({ ...view, session: spanId }),
  }

  const pages = lines.data?.pages ?? []
  const all = pages.flatMap((p) => p.lines)
  const last = pages[pages.length - 1]
  const cutShort = new Set<LogCutShort>(pages.flatMap((p) => p.cutShort))
  const searched = pages[0]?.searched
  const noLinesAtAll = !isFiltered(view) && !tailing && !view.group && lines.isSuccess && all.length === 0
  const showEmpty = noLinesAtAll && !hasLogSource && sources.isSuccess

  return (
    <Page
      className="max-w-none"
      actions={
        canAdd && (
          <Button asChild size="sm" variant="outline">
            <Link to={addLink}>
              <Plus />
              Add log sender
            </Link>
          </Button>
        )
      }
    >
      {showEmpty ? (
        <EmptyState
          icon={ScrollText}
          title="No logs yet"
          action={
            <Button asChild size="sm" variant={canAdd ? "default" : "outline"}>
              <Link to={addLink}>{canAdd ? "Add a log sender on the Sources page" : "See the Logs section of the Sources page"}</Link>
            </Button>
          }
        >
          <p>Flowmon collects logs from these senders, each added as a Data Source on the Sources page under Logs.</p>
          <ul className="list-disc pl-5">
            {senders.map(([name, what]) => (
              <li key={name}>
                <strong className="font-medium text-foreground">{name}.</strong> {what}
              </li>
            ))}
          </ul>
        </EmptyState>
      ) : (
        <Card>
          <CardHeader>
            <CardTitle>Log lines</CardTitle>
            <CardDescription>
              {tailing ? "Live: new lines that match, as they arrive. The time range doesn't apply." : <>Newest first, {range.phrase}. Click a line for its message and every field.</>}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <LogFilters
              view={view}
              facets={facets.data}
              sourceNames={sourceNames}
              tailOn={tailing}
              onTail={(on) => dispatch({ type: on ? "start" : "stop" })}
              onChange={apply}
            />
            <ActiveFilters view={view} onChange={apply} />
            {tailing ? (
              <TailView
                tail={tail}
                connected={connected}
                onPause={() => dispatch({ type: "pause" })}
                onResume={() => dispatch({ type: "resume" })}
                actions={actions}
              />
            ) : view.group ? (
              <GroupedView view={view} facets={facetsOf(facets.data, view.group)} error={facets.error} pending={facets.isPending} query={filterQuery} rangeKey={range.value} actions={actions} />
            ) : lines.isPending ? (
              <SectionSkeleton rows={10} />
            ) : lines.isError ? (
              <QueryError title="Couldn't load log lines" error={lines.error} />
            ) : all.length === 0 ? (
              <p className="text-sm text-muted-foreground">No log lines match in this time range.</p>
            ) : (
              <>
                <LogTable lines={all} actions={actions} />
                <div className="flex flex-wrap items-center justify-between gap-3 text-sm text-muted-foreground">
                  <span className="tabular-nums">
                    {formatNumber(all.length)} lines shown · {formatNumber(last?.scanned ?? 0)} searched
                  </span>
                  {lines.hasNextPage && (
                    <Button size="sm" variant="outline" disabled={lines.isFetchingNextPage} onClick={() => void lines.fetchNextPage()}>
                      Load more
                    </Button>
                  )}
                </div>
                {cutShort.has("regexRange") && searched && (
                  <p className="text-xs text-muted-foreground">
                    A regex searches at most the newest 24 hours: here {formatDateTime(searched.from)} to {formatDateTime(searched.to)}.
                  </p>
                )}
                {cutShort.has("timeout") && <p className="text-xs text-muted-foreground">The search ran out of time. Load more continues it.</p>}
              </>
            )}
          </CardContent>
        </Card>
      )}
      {view.session && <LogSessionSheet spanId={view.session} actions={actions} onClose={() => setView({ ...view, session: "" })} />}
    </Page>
  )
}

function GroupedView({
  view,
  facets,
  error,
  pending,
  query,
  rangeKey,
  actions,
}: {
  view: LogView
  facets: { value: string; count: number }[]
  error: Error | null
  pending: boolean
  query: URLSearchParams
  rangeKey: string
  actions: LineActions
}) {
  if (pending) return <SectionSkeleton rows={6} />
  if (error) return <QueryError title="Couldn't load the groups" error={error} />
  const dimension = view.group as Dimension
  const q = new URLSearchParams(query)
  q.delete(dimension)
  return <LogGroups dimension={dimension} groups={facets} query={q} rangeKey={rangeKey} actions={actions} />
}

function TailView({
  tail,
  connected,
  onPause,
  onResume,
  actions,
}: {
  tail: ReturnType<typeof useLogTail>["tail"]
  connected: boolean
  onPause: () => void
  onResume: () => void
  actions: LineActions
}) {
  const box = useRef<HTMLDivElement>(null)
  const waiting = pendingCount(tail)
  const lines = tail.mode === "off" ? [] : tail.lines
  return (
    <div className="relative">
      {waiting > 0 && (
        <div className="absolute inset-x-0 top-10 z-10 flex justify-center">
          <Button
            size="sm"
            className="shadow-md"
            onClick={() => {
              onResume()
              if (box.current) box.current.scrollTop = 0
            }}
          >
            <ArrowUp />
            {formatNumber(waiting)} new {waiting === 1 ? "line" : "lines"}
          </Button>
        </div>
      )}
      {!connected && <p className="pb-2 text-xs text-destructive">The stream dropped. Reconnecting.</p>}
      <div
        ref={box}
        className="max-h-[60vh] overflow-y-auto"
        onScroll={(e) => {
          if (e.currentTarget.scrollTop > 8) onPause()
        }}
      >
        {lines.length === 0 ? (
          <p className="text-sm text-muted-foreground">Waiting for lines that match.</p>
        ) : (
          <LogTable lines={lines} actions={actions} />
        )}
      </div>
    </div>
  )
}
