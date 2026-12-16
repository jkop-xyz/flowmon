import { Loader2 } from "lucide-react"
import type { ReactNode } from "react"

import { useTimeRange } from "@/lib/time-range"
import { cn } from "@/lib/utils"

/** What is loading, over the old data: "Loading the last 6 hours…". */
export function RefreshNote() {
  const { range } = useTimeRange()
  return (
    <span
      data-slot="refresh-note"
      className="pointer-events-none absolute top-[min(5rem,50%)] left-1/2 z-10 inline-flex -translate-x-1/2 -translate-y-1/2 items-center gap-1.5 rounded-full border bg-card px-3 py-1 text-xs text-foreground shadow-xs"
    >
      <Loader2 aria-hidden className="size-3 animate-spin motion-reduce:animate-none" />
      {range.window ? `Loading ${range.phrase}…` : `Loading the ${range.phrase}…`}
    </span>
  )
}

/**
 * A query that keeps its previous data (`placeholderData`) shows the last range's figures under the
 * new label until the new ones arrive. Whatever draws such a query says so: a Card takes
 * `refreshing={query.isPlaceholderData}`, anything else is wrapped in this. The colour drains and
 * a note says what is loading. A guard test fails when a file keeps previous data and does neither.
 */
export function Refreshing({ loading, children, className }: { loading: boolean; children: ReactNode; className?: string }) {
  return (
    <div className={cn("relative flex min-w-0 flex-col *:flex-1", loading && "stale", className)} aria-busy={loading || undefined}>
      {children}
      {loading && <RefreshNote />}
    </div>
  )
}
