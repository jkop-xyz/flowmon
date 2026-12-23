import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Trash2 } from "lucide-react"
import { useArrival } from "@/hooks/use-arrival"
import { useLocation } from "react-router"
import { Button } from "@/components/ui/button"
import { FormError, QueryError, Section, SectionHeading, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { useConfirm } from "@/hooks/use-confirm"
import { classificationHistoryId } from "@/lib/anchors"
import { decodeHash } from "@/lib/rows"
import { deleteClassificationChange } from "@/lib/api"
import { formatDateTime } from "@/lib/format"
import { useSaveMutation } from "@/lib/query-client"
import { classificationHistoryQuery, roots } from "@/lib/queries"

/** Every recorded classification change of an Exporter, each a dashed line on charts. */
export function ClassificationHistory({ address }: { address: string }) {
  const queryClient = useQueryClient()
  const query = useQuery(classificationHistoryQuery(address))
  const remove = useSaveMutation({
    mutationFn: (t: string) => deleteClassificationChange(address, t),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: classificationHistoryQuery(address).queryKey })
      void queryClient.invalidateQueries({ queryKey: roots.bandwidth })
    },
  }, { success: "Classification change removed.", failed: "Couldn't remove the change", show: (t: string) => `change-${t}` })
  const confirm = useConfirm()
  // Opened from a chart's link: here comes into view once the list is in.
  const { hash, key } = useLocation()
  const anchor = classificationHistoryId(address)
  useArrival(anchor, query.isSuccess && decodeHash(hash) === `#${anchor}`, key)
  const heading = (
    <SectionHeading
      title="Classification history"
      aside="Each change is a dashed line on traffic charts. Removing one only removes its line: Flows keep the classification they got."
    />
  )
  if (query.isPending) {
    return (
      <Section>
        {heading}
        <SectionSkeleton rows={2} />
      </Section>
    )
  }
  if (query.isLoadingError) {
    return (
      <Section>
        {heading}
        <QueryError title="Couldn't load the classification history" error={query.error} />
      </Section>
    )
  }
  const changes = query.data.changes
  return (
    <div id={anchor} tabIndex={-1} className="scroll-mt-4 outline-none">
      <Section>
        {heading}
        <RefreshError what="the classification history" query={query} />
        {changes.length === 0 ? (
          <p className="text-sm text-muted-foreground">No classification changes recorded.</p>
        ) : (
          <ul className="flex flex-col divide-y rounded-lg border text-sm">
            {changes.map((c) => (
              <li key={c.t} id={`change-${c.t}`} className="flex items-start justify-between gap-3 px-3 py-2">
                <span className="flex min-w-0 flex-col gap-0.5">
                  <span className="text-xs text-muted-foreground">{formatDateTime(c.t)}</span>
                  <span className="break-words">{c.description}</span>
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={`Remove the change at ${formatDateTime(c.t)}`}
                  disabled={remove.isPending && remove.variables === c.t}
                  onClick={async () => {
                    const ok = await confirm({
                      title: `Remove the change at ${formatDateTime(c.t)}?`,
                      body: <p>Its dashed line leaves the traffic charts. Flows keep the classification they got. This can't be undone.</p>,
                      confirmLabel: "Remove change",
                      destructive: true,
                    })
                    if (ok) remove.mutate(c.t)
                  }}
                >
                  <Trash2 /> Remove
                </Button>
              </li>
            ))}
          </ul>
        )}
        <FormError error={remove.error} />
      </Section>
    </div>
  )
}
