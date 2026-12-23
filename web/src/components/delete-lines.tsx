import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Trash2 } from "lucide-react"
import { useState } from "react"

import { Field, FormError } from "@/components/page"
import { DaysField, RadioCard } from "@/components/radio-card"
import { RefreshError } from "@/components/refresh-error"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { RadioGroup } from "@/components/ui/radio-group"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import type { DataSource } from "@/lib/api"
import { wholeDays } from "@/lib/days"
import { deletedWords, deleteLogLines, filterWords, flowmonSource, lineCount, logQuery, logsApi, severityNames, type LogView } from "@/lib/logs"
import { logDeleteCountQuery, logsRoot, logStoreSizesQuery, roots } from "@/lib/queries"
import { useSaveMutation } from "@/lib/query-client"
import { sourceName } from "@/lib/names"
import { useSources } from "@/lib/sources"
import { resolveRange, useTimeRange } from "@/lib/time-range"

const ANY = "any"
/** Every Data Source but Flowmon. */
const EVERY = "every"

type Which = "all" | "older" | "matching"

/** "debug" for the last severity, else "info and less severe". */
const downFrom = (severity: string) => (severity === "debug" ? "Only debug" : `${severity[0].toUpperCase()}${severity.slice(1)} and less severe`)

type DeleteLinesProps = { view: LogView; seen: string[]; onEmptied: () => void }

type FormProps = {
  /** The Data Source that is picked at first, "" for none. */
  source: string
  /** Which lines are picked at first; by default those the page's filters match, else all. */
  start?: Which
  seen: string[]
  /** The Logs page's filters, whose lines can then be picked. */
  page?: LogView
  onEmptied?: () => void
}

/**
 * Deletes lines of one Data Source, the one the Logs page is filtered to unless another is
 * picked: all of them, or those that the page's filters match. `seen` are the IDs of the Data
 * Sources the page has lines of, deleted ones too. `onEmptied` is called when the picked one no
 * longer exists and has no lines left, so the page can let go of it.
 */
export function DeleteLines({ view, seen, onEmptied }: DeleteLinesProps) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button size="sm" variant="outline" onClick={() => setOpen(true)}>
        <Trash2 />
        Delete lines
      </Button>
      <DeleteLinesDialog open={open} setOpen={setOpen} source={view.source} seen={seen} page={view} onEmptied={onEmptied} />
    </>
  )
}

/** The same for the row of one Data Source in a table: a bin that opens the dialog with it picked. */
export function DeleteSourceLines({ source, seen }: { source: string; seen: string[] }) {
  const [open, setOpen] = useState(false)
  const sources = useSources()
  return (
    <>
      <Button size="icon-sm" variant="ghost" aria-label={`Delete lines of ${sourceName(source, sources.data, seen).text}`} title="Delete lines" onClick={() => setOpen(true)}>
        <Trash2 />
      </Button>
      <DeleteLinesDialog open={open} setOpen={setOpen} source={source} seen={seen} />
    </>
  )
}

/** Deletes old lines, of every Data Source unless one is picked. */
export function DeleteOldLines({ seen }: { seen: string[] }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button size="sm" variant="outline" onClick={() => setOpen(true)}>
        <Trash2 />
        Delete old lines
      </Button>
      <DeleteLinesDialog open={open} setOpen={setOpen} source={EVERY} start="older" seen={seen} />
    </>
  )
}

function DeleteLinesDialog({ open, setOpen, ...form }: FormProps & { open: boolean; setOpen: (open: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent className="top-1/2 left-1/2 max-h-[calc(100svh-2rem)] w-[30rem] max-w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 gap-4 overflow-y-auto rounded-xl border p-5">
        <DeleteLinesForm {...form} onClose={() => setOpen(false)} />
      </DialogContent>
    </Dialog>
  )
}

function DeleteLinesForm({ source: initial, start, page, seen, onEmptied, onClose }: FormProps & { onClose: () => void }) {
  const queryClient = useQueryClient()
  const sources = useSources()
  const { range } = useTimeRange()
  // The lines counted are the lines deleted, so "now" is when the dialog opened.
  const [window] = useState(() => resolveRange(range))
  const [now] = useState(() => new Date())
  const collectsLogs = (s: DataSource) => sources.data?.kinds.find((k) => k.name === s.kind)?.category === "logs"
  // Flowmon's own lines can't be deleted.
  const sizes = useQuery(logStoreSizesQuery())
  const ids = [
    ...new Set([initial, ...(sources.data?.sources ?? []).filter(collectsLogs).map((s) => s.id), ...seen, ...(sizes.data?.sources ?? []).map((s) => s.source)]),
  ].filter((id) => id && id !== flowmonSource && id !== EVERY)
  const [picked, setPicked] = useState(initial === flowmonSource ? "" : initial)
  const id = picked || (ids.length === 1 ? ids[0] : "")
  const every = id === EVERY
  const view = page && { ...page, source: "" }
  const words = view ? filterWords(view) : []
  const [which, setWhich] = useState<Which>(start ?? (words.length > 0 ? "matching" : "all"))
  const [atMost, setAtMost] = useState(ANY)
  const [days, setDays] = useState("7")
  const olderThan = wholeDays(days)

  const { source } = sourceName(id, sources.data, ids)
  const gone = !!id && !every && !!sources.data && !source
  const query = view && which === "matching" ? logQuery(view, window) : new URLSearchParams()
  for (const v of every ? ids : [id]) query.append("source", v)
  // A deleted Data Source sends nothing more, and its sender's clock may have been ahead.
  if (which === "all" && !(gone && atMost === ANY)) query.set("to", now.toISOString())
  if (which === "older" && olderThan) query.set("to", new Date(now.getTime() - olderThan * 86_400_000).toISOString())
  if (atMost !== ANY) query.set("atMost", atMost)

  // Deleted ones are known from the sizes, which can take a while to measure.
  const ready = !!id && (!every || !!sizes.data?.complete) && (which !== "older" || !!olderThan)
  const count = useQuery(logDeleteCountQuery(query.toString(), ready))
  const n = count.data?.count
  const atLeast = !!count.data && count.data.cutShort.length > 0
  const remove = useSaveMutation(
    {
      mutationFn: () => deleteLogLines(query),
      onSuccess: () => {
        void queryClient.invalidateQueries({ queryKey: logsRoot(logsApi) })
        void queryClient.invalidateQueries({ queryKey: roots.logCount })
        void queryClient.invalidateQueries({ queryKey: roots.logStore })
        onClose()
        if (gone && which === "all" && atMost === ANY && initial === id) onEmptied?.()
      },
    },
    { success: (_sent, d) => deletedWords(d), failed: "Couldn't delete the log lines" },
  )

  return (
    <>
      <DialogTitle>Delete log lines</DialogTitle>
      <DialogDescription>
        {gone ? "This Data Source was deleted, and its lines are still stored." : every ? "Flowmon's own lines stay, and so do those that arrive from now on." : "Lines that arrive from now on stay."}
      </DialogDescription>
      <Field id="delete-source" label="Data Source">
        <Select value={id} onValueChange={setPicked}>
          <SelectTrigger id="delete-source" size="sm" className="w-full">
            <SelectValue placeholder="Pick a Data Source" />
          </SelectTrigger>
          <SelectContent>
            {ids.length > 1 && <SelectItem value={EVERY}>Every Data Source</SelectItem>}
            {ids.map((v) => (
              <SelectItem key={v} value={v}>
                {sourceName(v, sources.data, ids).text}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
      <RadioGroup aria-label="Which lines" value={which} onValueChange={(v) => setWhich(v as Which)} className="gap-3">
        <RadioCard id="delete-all" value="all" title={every ? "All lines" : "All of its lines"}>
          However old they are.
        </RadioCard>
        <RadioCard id="delete-older" value="older" title="Old lines">
          Those older than a number of days.
        </RadioCard>
        {page && (
          <RadioCard id="delete-matching" value="matching" title="Lines that match this page's filters">
            {[range.phrase[0].toUpperCase() + range.phrase.slice(1), ...words].join(", ")}. Change the page's filters to pick others.
          </RadioCard>
        )}
      </RadioGroup>
      {which === "older" && (
        <DaysField id="delete-days" label="Older than (days)" value={days} onChange={setDays} error={olderThan ? undefined : "Enter whole days, 1 or more."} />
      )}
      <Field id="delete-severity" label="Severity">
        <Select value={atMost} onValueChange={setAtMost}>
          <SelectTrigger id="delete-severity" size="sm" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ANY}>Every severity</SelectItem>
            {severityNames.slice(1).toReversed().map((s) => (
              <SelectItem key={s} value={s}>
                {downFrom(s)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
      {every && <RefreshError what="the Data Sources with lines" query={sizes} />}
      <RefreshError what="the count of lines" query={count} />
      <p role="status" className="text-sm">
        {!id ? (
          <span className="text-muted-foreground">Pick a Data Source to see how many lines that is.</span>
        ) : every && !sizes.data?.complete ? (
          sizes.isLoadingError ? "The Data Sources with lines couldn't be read. Pick one instead." : <span className="text-muted-foreground">Counting…</span>
        ) : !ready ? null : count.isLoadingError ? (
          "The lines couldn't be counted."
        ) : n === undefined || count.isPlaceholderData ? (
          <span className="text-muted-foreground">Counting…</span>
        ) : n === 0 && !atLeast ? (
          "No lines match."
        ) : (
          <>
            <span className="font-medium tabular-nums">
              {atLeast && "At least "}
              {lineCount(n)}
            </span>{" "}
            will be deleted. They can't be brought back.
          </>
        )}
      </p>
      <FormError error={remove.error} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button variant="destructive" disabled={!ready || remove.isPending || count.isPlaceholderData || count.isPending || (n === 0 && !atLeast)} onClick={() => remove.mutate()}>
          {remove.isPending ? "Deleting…" : "Delete lines"}
        </Button>
      </div>
    </>
  )
}
