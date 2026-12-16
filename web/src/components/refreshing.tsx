import { Loader2 } from "lucide-react"
import type { ReactNode } from "react"

import { useTimeRange } from "@/lib/time-range"
import { cn } from "@/lib/utils"

/**
 * Wraps what a query draws and says so while that query shows the previous range's data
 * (`isPlaceholderData`): the colour drains and a note says what is loading. Every query that
 * keeps its previous data (`keepPreviousData`) draws through this, so no card passes off old
 * data under a new label (a guard test checks it).
 */
export function Refreshing({
  loading,
  children,
  className,
}: {
  /** The query's `isPlaceholderData`. */
  loading: boolean
  children: ReactNode
  className?: string
}) {
  const { range } = useTimeRange()
  return (
    <div className={cn("relative flex min-w-0 flex-col [&>:first-child]:flex-1", className)} aria-busy={loading || undefined}>
      <div className={cn("contents", loading && "[&>*]:stale")}>{children}</div>
      {loading && (
        <span className="pointer-events-none absolute top-2 right-2 z-10 inline-flex items-center gap-1.5 rounded-full border bg-card px-2 py-0.5 text-xs text-muted-foreground shadow-xs">
          <Loader2 aria-hidden className="size-3 animate-spin motion-reduce:animate-none" />
          {range.window ? `Loading ${range.phrase}…` : `Loading the ${range.phrase}…`}
        </span>
      )}
    </div>
  )
}
