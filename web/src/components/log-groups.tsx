import { useInfiniteQuery } from "@tanstack/react-query"
import { ChevronRight } from "lucide-react"
import { useState } from "react"

import { LogTable, type LineActions } from "@/components/log-table"
import { QueryError, SectionSkeleton } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { formatNumber } from "@/lib/format"
import { fetchLogs, type Dimension, type LogApi, type LogFacet } from "@/lib/logs"
import { useSourceName } from "@/lib/names"
import { cn } from "@/lib/utils"

/** The groups of a grouping, each with its count; opening one lists its lines. */
export function LogGroups({
  api,
  dimension,
  groups,
  query,
  rangeKey,
  actions,
  hideHost,
}: {
  hideHost?: boolean
  api: LogApi
  dimension: Dimension
  groups: LogFacet[]
  /** The filters and time range, without the grouped field. */
  query: URLSearchParams
  rangeKey: string
  actions: LineActions
}) {
  const shown = groups.filter((g) => g.value !== "")
  if (shown.length === 0) return <p className="text-sm text-muted-foreground">No lines have a {dimension} in this view.</p>
  return (
    <div className="flex flex-col divide-y rounded-lg border">
      {shown.map((g) => (
        <Group key={g.value} api={api} dimension={dimension} group={g} query={query} rangeKey={rangeKey} actions={actions} hideHost={hideHost} />
      ))}
    </div>
  )
}

function Group({ api, dimension, group, query, rangeKey, actions, hideHost }: { hideHost?: boolean; api: LogApi; dimension: Dimension; group: LogFacet; query: URLSearchParams; rangeKey: string; actions: LineActions }) {
  const [open, setOpen] = useState(false)
  const q = new URLSearchParams(query)
  q.set(dimension, group.value)
  const lines = useInfiniteQuery({
    queryKey: [api.base, "group", dimension, group.value, rangeKey, q.toString()],
    queryFn: ({ pageParam, signal }) => fetchLogs(api, q, pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled: open,
  })
  const all = lines.data?.pages.flatMap((p) => p.lines) ?? []
  const source = useSourceName(dimension === "source" ? group.value : "")
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger className="flex w-full items-center gap-2 px-3 py-2 text-left text-sm hover:bg-muted/50">
        <ChevronRight className={cn("size-4 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")} />
        {dimension === "source" ? (
          <span className="min-w-0 flex-1 truncate">{source.text}</span>
        ) : (
          <span className="min-w-0 flex-1 truncate font-mono">{group.value}</span>
        )}
        <span className="tabular-nums text-muted-foreground">{formatNumber(group.count)} lines</span>
      </CollapsibleTrigger>
      <CollapsibleContent className="border-t px-1 py-2">
        {lines.isPending ? (
          <SectionSkeleton rows={3} />
        ) : lines.isError ? (
          <QueryError title="Couldn't load the lines" error={lines.error} />
        ) : (
          <>
            <LogTable lines={all} actions={actions} hideHost={hideHost} />
            {lines.hasNextPage && (
              <div className="p-2">
                <Button size="sm" variant="outline" disabled={lines.isFetchingNextPage} onClick={() => void lines.fetchNextPage()}>
                  Load more
                </Button>
              </div>
            )}
          </>
        )}
      </CollapsibleContent>
    </Collapsible>
  )
}

