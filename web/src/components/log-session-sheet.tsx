import { useQuery } from "@tanstack/react-query"

import { LogTable, type LineActions } from "@/components/log-table"
import { QueryError, SectionSkeleton } from "@/components/page"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { fetchLogSession, type LogApi } from "@/lib/logs"

/** Every line of one Session (one span ID), oldest first. */
export function LogSessionSheet({ api, spanId, actions, onClose }: { api: LogApi; spanId: string; actions: LineActions; onClose: () => void }) {
  const query = useQuery({
    queryKey: [api.base, "session", spanId],
    queryFn: ({ signal }) => fetchLogSession(api, spanId, signal),
    enabled: !!spanId,
    retry: false,
  })
  return (
    <Sheet open={!!spanId} onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="w-full overflow-y-auto sm:max-w-2xl data-[side=right]:sm:max-w-2xl">
        <SheetHeader>
          <SheetTitle>Session</SheetTitle>
          <SheetDescription>
            Every line of span <span className="font-mono">{spanId}</span>, in order.
          </SheetDescription>
        </SheetHeader>
        <div className="flex flex-col gap-3 px-4 pb-6">
          {query.isPending ? (
            <SectionSkeleton rows={6} />
          ) : query.isError ? (
            <QueryError title="Couldn't load the Session" error={query.error} />
          ) : query.data.lines.length === 0 ? (
            <p className="text-sm text-muted-foreground">No lines have this span ID. They may have been removed by retention.</p>
          ) : (
            <>
              <LogTable lines={query.data.lines} actions={actions} compact />
              {query.data.cutShort.length > 0 && (
                <p className="text-xs text-muted-foreground">
                  {query.data.cutShort.includes("limit") ? "Only the first 10,000 lines are shown." : "The search ran out of time, so some lines may be missing."}
                </p>
              )}
            </>
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}
