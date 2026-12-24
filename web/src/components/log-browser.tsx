import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowUp, Download } from "lucide-react"
import { useCallback, useEffect, useMemo, type ReactNode } from "react"
import { useSearchParams } from "react-router"

import { DeleteLines } from "@/components/delete-lines"
import { LogGroups } from "@/components/log-groups"
import { LogHistogram } from "@/components/log-histogram"
import { ActiveFilters, LogFilters } from "@/components/log-filters"
import { LogSessionSheet } from "@/components/log-session-sheet"
import { LogTable, type LineActions } from "@/components/log-table"
import { FormError, QueryError, Section, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Refreshing } from "@/components/refreshing"
import { Button } from "@/components/ui/button"
import { useLogTail, type Stream } from "@/hooks/use-log-tail"
import { useTopInView } from "@/hooks/use-top-in-view"
import { logsWindowSubject } from "@/lib/log-links"
import { pendingCount } from "@/lib/log-tail"
import { formatDateTime, formatNumber } from "@/lib/format"
import {
  facetsOf,
  isFiltered,
  logQuery,
  parseLogView,
  readOwnLines,
  storeOwnLines,
  toJSONL,
  withLogView,
  type Dimension,
  type LogApi,
  type LogCutShort,
  type LogLine,
  type LogView,
} from "@/lib/logs"
import { resolveRange, useTimeRange, type TimeRange } from "@/lib/time-range"
import { logFacetsQuery, logLinesQuery, logsRoot } from "@/lib/queries"

/** The view, kept in the URL next to the time range, so a filtered view can be linked to and survives a reload. */
function useLogView() {
  const [params, setParams] = useSearchParams()
  const named = useMemo(() => parseLogView(params), [params])
  const view = useMemo(() => ({ ...named, own: named.own ?? readOwnLines() }), [named])
  // The URL says whether Flowmon's own lines show only once a link or the switch did.
  const setView = (next: LogView) =>
    setParams((prev) => withLogView(prev, { ...next, own: next.own === view.own ? named.own : next.own }), { replace: true })
  return { view, setView }
}


export type LogBrowserProps = {
  /** Where the lines come from: the Logs page and System logs share everything else. */
  api: LogApi
  /** Dimensions with no menu and no grouping. */
  hide?: Dimension[]
  /** Another name for a dimension's menu. */
  labels?: Partial<Record<Dimension, string>>
  /** Offers a switch that hides Flowmon's own lines (for those who may read them). */
  ownLines?: boolean
  /** Shown instead of the card when no line exists at all and nothing is filtered. */
  emptyWhenNoLines?: ReactNode
  /** Said above the lines, but not above `emptyWhenNoLines`. */
  notice?: ReactNode
  /** Adds a Download button that saves the shown lines as JSON Lines under this file name prefix. */
  downloadAs?: string
  /** Notes below the table: why lines may be missing. */
  notes?: (cutShort: Set<LogCutShort>) => ReactNode
  /** A chart of the lines per step by severity above the list, which only the Log Store's API has. */
  histogram?: boolean
  /** Offers to delete lines. */
  canDelete?: boolean
}

/** How often the newest lines are fetched while the start of the list is in view. */
const pollMs = 30_000

/** The table, filters, Live tail, groups and Sessions of Log Lines, over whichever API it is given. */
export function LogBrowser({ api, hide, labels, ownLines, emptyWhenNoLines, notice, downloadAs, notes, histogram, canDelete }: LogBrowserProps) {
  const { range } = useTimeRange()
  const { view, setView } = useLogView()
  const queryClient = useQueryClient()
  // Stands above the lines, in either mode.
  const { atTop, mark, showTop } = useTopInView()

  // Live tail has no time range: it shows what arrives now.
  const tailQuery = logQuery(view, undefined, ownLines).toString()
  const { tail, stream, dispatch } = useLogTail(api, tailQuery)
  const tailing = tail.mode !== "off"
  const pause = useCallback(() => dispatch({ type: "pause" }), [dispatch])
  const resume = useCallback(() => dispatch({ type: "resume" }), [dispatch])

  // The time range is resolved when fetching; a preset's key stays put so polling doesn't refetch.
  const window = resolveRange(range)
  const filterQuery = logQuery(view, window, ownLines)
  const lines = useInfiniteQuery(logLinesQuery(range, api, { tailQuery, filterQuery, enabled: !tailing && !view.group, ms: atTop && pollMs }))
  const facets = useQuery(logFacetsQuery(range, api, tailQuery, filterQuery))
  // One menu lists apps and units, and picking one lets go of the other, so neither narrows it.
  // It is the same query as the one above while no app or unit is picked.
  // not dimmed: a menu keeps its last entries while it loads, like the menus of `facets`.
  const originView = { ...view, app: "", unit: "" }
  const origins = useQuery(logFacetsQuery(range, api, logQuery(originView, undefined, ownLines).toString(), logQuery(originView, window, ownLines)))

  const apply = (next: LogView) => setView({ ...next, session: "" })
  const actions: LineActions = {
    filterDimension: (dim: Dimension, value) => apply({ ...view, [dim]: value }),
    filterField: (name, value) => {
      const f = `${name}=${value}`
      apply({ ...view, fields: view.fields.includes(f) ? view.fields : [...view.fields, f] })
    },
    filterTrace: (traceId) => apply({ ...view, trace: traceId }),
    filterMention: (address) => apply({ ...view, mention: address }),
    filterDevice: (mac) => apply({ ...view, device: mac }),
    showSession: (spanId) => setView({ ...view, session: spanId }),
  }

  const pages = lines.data?.pages ?? []
  const all = pages.flatMap((p) => p.lines)
  const last = pages[pages.length - 1]
  const cutShort = new Set<LogCutShort>(pages.flatMap((p) => p.cutShort))
  const searched = pages[0]?.searched
  const noLinesAtAll = !isFiltered(view) && !tailing && !view.group && !!lines.data && all.length === 0
  const shown: LogLine[] = tail.mode === "off" ? all : tail.lines
  const hideHost = hide?.includes("host")

  if (noLinesAtAll && emptyWhenNoLines) return <>{emptyWhenNoLines}</>

  return (
    <>
      {notice}
      <Section
        title="Log lines"
        description={
          <>
            {tailing ? "Live: new lines that match, as they arrive, whatever the time range." : <>Newest first, {range.phrase}. Click a line for its message and every field.</>}
          </>
        }
        action={
          <>
            {canDelete && (
              <DeleteLines view={view} seen={facetsOf(facets.data, "source").map((f) => f.value)} onEmptied={() => apply({ ...view, source: "" })} />
            )}
            {downloadAs && (
              <Button size="sm" variant="outline" disabled={shown.length === 0} onClick={() => download(downloadAs, shown)}>
                <Download />
                Download
              </Button>
            )}
          </>
        }
        className="gap-4"
      >
        <LogFilters
          view={view}
          facets={facets.data}
          origins={origins.data}
          onScreen={shown}
          tailOn={tailing}
          onTail={(on) => dispatch({ type: on ? "start" : "stop" })}
          onChange={(next) => {
            if (next.own !== undefined && next.own !== view.own) storeOwnLines(next.own)
            apply(next)
          }}
          onSearch={() => void queryClient.invalidateQueries({ queryKey: logsRoot(api) })}
          hide={hide}
          labels={labels}
          ownLines={ownLines}
        />
        <ActiveFilters view={view} onChange={apply} />
        {histogram && (
          <LogHistogram
            view={view}
            mayHideOwn={ownLines}
            subject={logsWindowSubject(view, all)}
            onSeverity={(severity) => apply({ ...view, severity })}
          />
        )}
        {!tailing && <RefreshError what="log lines" query={view.group ? facets : lines} />}
        <div ref={mark} aria-hidden className="-mb-4" />
        {tailing ? (
          <TailView
            atTop={atTop}
            tail={tail}
            stream={stream}
            onPause={pause}
            onResume={resume}
            onShowTop={showTop}
            actions={actions}
            hideHost={hideHost}
            anywhere={view.anywhere}
          />
        ) : view.group ? (
          <Refreshing loading={facets.isPlaceholderData}>
            <GroupedView api={api} view={view} facets={facetsOf(facets.data, view.group)} error={facets.isLoadingError ? facets.error : null} pending={facets.isPending} query={filterQuery} range={range} actions={actions} hideHost={hideHost} />
          </Refreshing>
        ) : lines.isPending ? (
          <SectionSkeleton rows={10} />
        ) : lines.isLoadingError ? (
          <QueryError title="Couldn't load log lines" error={lines.error} />
        ) : all.length === 0 ? (
          <p className="text-sm text-muted-foreground">No log lines match in this time range.</p>
        ) : (
          <>
            <Refreshing loading={lines.isPlaceholderData}>
              <LogTable lines={all} actions={actions} hideHost={hideHost} anywhere={view.anywhere} />
            </Refreshing>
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
            <FormError error={lines.isFetchNextPageError ? lines.error : null} />
            {cutShort.has("regexRange") && searched && (
              <p className="text-xs text-muted-foreground">
                A regex searches at most the newest 24 hours: here {formatDateTime(searched.from)} to {formatDateTime(searched.to)}.
              </p>
            )}
            {cutShort.has("timeout") && <p className="text-xs text-muted-foreground">The search ran out of time. Load more continues it.</p>}
            {notes?.(cutShort)}
          </>
        )}
      </Section>
      {view.session && <LogSessionSheet api={api} spanId={view.session} actions={actions} onClose={() => setView({ ...view, session: "" })} />}
    </>
  )
}

/** Saves the lines as a JSON Lines file, for attaching to a bug report. */
function download(prefix: string, lines: LogLine[]) {
  const url = URL.createObjectURL(new Blob([toJSONL(lines)], { type: "application/x-ndjson" }))
  const a = document.createElement("a")
  a.href = url
  a.download = `${prefix}-${new Date().toISOString().replace(/[:.]/g, "-")}.jsonl`
  a.click()
  URL.revokeObjectURL(url)
}

function GroupedView({
  hideHost,
  api,
  view,
  facets,
  error,
  pending,
  query,
  range,
  actions,
}: {
  hideHost?: boolean
  api: LogApi
  view: LogView
  facets: { value: string; count: number }[]
  error: Error | null
  pending: boolean
  query: URLSearchParams
  range: TimeRange
  actions: LineActions
}) {
  if (pending) return <SectionSkeleton rows={6} />
  if (error) return <QueryError title="Couldn't load the groups" error={error} />
  const dimension = view.group as Dimension
  const q = new URLSearchParams(query)
  q.delete(dimension)
  return <LogGroups hideHost={hideHost} api={api} dimension={dimension} groups={facets} query={q} range={range} actions={actions} anywhere={view.anywhere} />
}

/**
 * The lines of Live tail, laid out as the list is without it. It pauses while the start of the
 * lines is scrolled out of view, so that what is read stays where it is.
 */
function TailView({
  hideHost,
  anywhere,
  tail,
  stream,
  atTop,
  onPause,
  onResume,
  onShowTop,
  actions,
}: {
  hideHost?: boolean
  anywhere?: string
  tail: ReturnType<typeof useLogTail>["tail"]
  stream: Stream
  atTop: boolean
  onPause: () => void
  onResume: () => void
  onShowTop: () => void
  actions: LineActions
}) {
  const waiting = pendingCount(tail)
  const lines = tail.mode === "off" ? [] : tail.lines
  const { mode } = tail
  useEffect(() => {
    if (!atTop && mode === "live") onPause()
    if (atTop && mode === "paused") onResume()
  }, [atTop, mode, onPause, onResume])
  return (
    // As tall as a window, so that the page doesn't jump while the first lines are on their way.
    <div className="flex min-h-svh flex-col">
      {waiting > 0 && (
        <div className="pointer-events-none fixed inset-x-0 top-4 z-20 flex justify-center">
          <Button size="sm" className="pointer-events-auto shadow-md" onClick={onShowTop}>
            <ArrowUp />
            {formatNumber(waiting)} new {waiting === 1 ? "line" : "lines"}
          </Button>
        </div>
      )}
      {stream.state === "dropped" && <p className="pb-2 text-xs text-destructive">The stream dropped. Reconnecting.</p>}
      {stream.state === "refused" && (
        <p role="alert" className="pb-2 text-xs text-destructive">
          The stream stopped, and no new lines arrive: {stream.why}.
        </p>
      )}
      {lines.length === 0 ? (
        stream.state !== "refused" && <p className="text-sm text-muted-foreground">Waiting for lines that match.</p>
      ) : (
        <LogTable lines={lines} actions={actions} hideHost={hideHost} anywhere={anywhere} />
      )}
    </div>
  )
}
