import { QueryError } from "@/components/page"
import { useConnection } from "@/hooks/use-connection"
import { clockTime } from "@/lib/format"

type Refreshed = { isLoadingError: boolean; isFetchNextPageError?: boolean; error: Error | null; dataUpdatedAt: number }

/**
 * Goes above what a query draws, and says that its last refresh failed and from when the data on screen is.
 * What was drawn stays: only `isLoadingError`, when there is nothing to show, replaces it with a QueryError.
 * Several queries that are drawn as one get one message. Nothing while Flowmon can't be reached, since the
 * layout then says that and the time once for the whole page. A failed "Load more" is said at its button.
 */
export function RefreshError({ what, query, className }: { what: string; query: Refreshed | Refreshed[]; className?: string }) {
  const { unreachable } = useConnection()
  const failed = [query].flat().find((q) => q.error && !q.isLoadingError && !q.isFetchNextPageError)
  if (!failed || unreachable) return null
  return (
    <div className={className}>
      <QueryError title={`Couldn't refresh ${what}, so this is from ${clockTime(failed.dataUpdatedAt)}`} error={failed.error!} />
    </div>
  )
}
