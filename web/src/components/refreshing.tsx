import { Loader2 } from "lucide-react"
import type { ReactNode } from "react"

import { useTimeRange } from "@/lib/time-range"
import { cn } from "@/lib/utils"

/**
 * What is loading, over the old data: "Loading the last 6 hours…". Centred near the top of a card
 * or page; `corner` puts it in the top right of a block that has no header to keep clear.
 */
export function RefreshNote({ corner }: { corner?: boolean }) {
  const { range } = useTimeRange()
  return (
    <span
      data-slot="refresh-note"
      className={cn(
        "pointer-events-none absolute z-10 inline-flex items-center gap-1.5 rounded-full border bg-card px-3 py-1 text-xs text-foreground shadow-xs",
        corner ? "top-2 right-2" : "top-[min(5rem,50%)] left-1/2 -translate-x-1/2 -translate-y-1/2",
      )}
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
      {loading && <RefreshNote corner />}
    </div>
  )
}
