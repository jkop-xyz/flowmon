import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Trash2 } from "lucide-react"
import { useState } from "react"

import { FormError } from "@/components/page"
import { DaysField, RadioCard } from "@/components/radio-card"
import { RefreshError } from "@/components/refresh-error"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { RadioGroup } from "@/components/ui/radio-group"
import { deleteOldFlowData, type FlowKind, type OldFlowData } from "@/lib/api"
import { daysText, wholeDays } from "@/lib/days"
import { oldFlowDataQuery } from "@/lib/queries"
import { useSaveMutation } from "@/lib/query-client"

const choices = {
  raw: { kinds: ["raw"], title: "Raw Flows", hint: "They take the most space. Charts and top lists keep their history." },
  minute: { kinds: ["raw", "minute"], title: "Raw Flows and minute Rollups", hint: "Charts of those days are left with one value an hour." },
  all: { kinds: ["raw", "minute", "hour", "dns"], title: "Everything", hint: "Hour Rollups and DNS Queries too. Nothing is left to show for those days. Hour Rollups go a whole month at a time." },
  dns: { kinds: ["dns"], title: "DNS Queries", hint: "Only the lookups. Flows stay." },
} satisfies Record<string, { kinds: FlowKind[]; title: string; hint: string }>
type Choice = keyof typeof choices

const kindNames: Record<FlowKind, string> = { raw: "raw Flows", minute: "minute Rollups", hour: "hour Rollups", dns: "DNS Queries" }
const dayFormat = new Intl.DateTimeFormat(undefined, { year: "numeric", month: "short", day: "numeric", timeZone: "UTC" })

/** Deletes the Flow Data older than a number of days once, whatever its retention. */
export function DeleteFlowData() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button size="sm" variant="outline" className="self-start" onClick={() => setOpen(true)}>
        <Trash2 />
        Delete old data
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="top-1/2 left-1/2 max-h-[calc(100svh-2rem)] w-[30rem] max-w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 gap-4 overflow-y-auto rounded-xl border p-5">
          <DeleteFlowDataForm onClose={() => setOpen(false)} />
        </DialogContent>
      </Dialog>
    </>
  )
}

function DeleteFlowDataForm({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient()
  const [choice, setChoice] = useState<Choice>("raw")
  const [typed, setTyped] = useState("7")
  const days = wholeDays(typed)
  const kinds: FlowKind[] = choices[choice].kinds
  const old = useQuery(oldFlowDataQuery(kinds, days))
  const some = !!old.data && kinds.some((k) => (old.data[k]?.days ?? 0) > 0)
  const remove = useSaveMutation(
    {
      mutationFn: () => deleteOldFlowData(kinds, days!),
      onSuccess: () => {
        // Charts, top lists and Flows of those days are gone from every page.
        void queryClient.invalidateQueries()
        onClose()
      },
    },
    { success: (_sent, d) => (d.done ? "Old data deleted." : "The old data is being deleted. That can take a few minutes."), failed: "Couldn't delete the old data" },
  )
  return (
    <>
      <DialogTitle>Delete old Flow data</DialogTitle>
      <DialogDescription>Once, whatever the retention is. Whole days go, in days of UTC.</DialogDescription>
      <RadioGroup aria-label="What to delete" value={choice} onValueChange={(v) => setChoice(v as Choice)} className="gap-3">
        {(Object.keys(choices) as Choice[]).map((c) => (
          <RadioCard key={c} id={`flow-delete-${c}`} value={c} title={choices[c].title}>
            {choices[c].hint}
          </RadioCard>
        ))}
      </RadioGroup>
      <DaysField id="flow-delete-days" label="Older than (days)" value={typed} onChange={setTyped} error={days ? undefined : "Enter whole days, 1 to 730."} />
      <RefreshError what="what would be deleted" query={old} />
      <div role="status" className="text-sm">
        {!days ? null : old.isLoadingError ? (
          "What would be deleted couldn't be read."
        ) : !old.data || old.isPlaceholderData ? (
          <span className="text-muted-foreground">Looking…</span>
        ) : !some ? (
          "Nothing is that old."
        ) : (
          <>
            <p>This will be deleted, and can't be brought back:</p>
            <ul className="mt-1 list-disc pl-5">{kinds.map((k) => <Gone key={k} name={kindNames[k]} old={old.data[k]} />)}</ul>
          </>
        )}
      </div>
      <FormError error={remove.error} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button variant="destructive" disabled={!days || !some || old.isPlaceholderData || remove.isPending} onClick={() => remove.mutate()}>
          {remove.isPending ? "Deleting…" : "Delete old data"}
        </Button>
      </div>
    </>
  )
}

function Gone({ name, old }: { name: string; old?: OldFlowData[FlowKind] }) {
  if (!old?.oldest || !old.newest) return null
  return (
    <li>
      <span className="font-medium">{daysText(old.days)}</span> of {name}, {dayFormat.formatRange(new Date(old.oldest), new Date(old.newest))}
    </li>
  )
}
