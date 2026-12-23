import { useQuery } from "@tanstack/react-query"
import { Pencil } from "lucide-react"
import { useState, type FormEvent } from "react"

import { Link } from "@/components/link"
import { FormError } from "@/components/page"
import { DaysField, RadioCard } from "@/components/radio-card"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { RadioGroup } from "@/components/ui/radio-group"
import { useCan } from "@/hooks/use-can"
import { useSaveSetting } from "@/hooks/use-save-setting"
import type { Settings } from "@/lib/api"
import { daysText, wholeDays } from "@/lib/days"
import { flowmonSource } from "@/lib/logs"
import { sourceName } from "@/lib/names"
import { settingsQuery } from "@/lib/queries"
import { useSources } from "@/lib/sources"

const general = (settings: Settings) => Math.round(settings.retention.logs.seconds / 864) / 100

/** How long the lines of a Data Source are kept, which those who may can change for it alone. */
export function SourceRetention({ source, among }: { source: string; among: string[] }) {
  const settings = useQuery(settingsQuery()).data
  const canWrite = useCan("settings:write")
  const sources = useSources()
  const [open, setOpen] = useState(false)
  if (source === flowmonSource)
    return (
      <Link to="/settings/diagnostics" className="underline-offset-4 hover:underline">
        as set in Diagnostics
      </Link>
    )
  if (!settings) return <span className="text-muted-foreground">…</span>
  const own = settings.logSourceRetentionDays?.[source]
  const text = <span className={own ? undefined : "text-muted-foreground"}>{daysText(own ?? general(settings))}</span>
  if (!canWrite) return text
  const name = sourceName(source, sources.data, among).text
  return (
    <>
      <Button size="sm" variant="ghost" className="-my-1.5 h-7 px-2" aria-label={`Kept for ${daysText(own ?? general(settings))}. Change it for ${name}`} onClick={() => setOpen(true)}>
        {text}
        <Pencil className="size-3.5" />
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="top-1/2 left-1/2 max-h-[calc(100svh-2rem)] w-[30rem] max-w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 gap-4 overflow-y-auto rounded-xl border p-5">
          <SourceRetentionForm source={source} name={name} settings={settings} onClose={() => setOpen(false)} />
        </DialogContent>
      </Dialog>
    </>
  )
}

function SourceRetentionForm({ source, name, settings, onClose }: { source: string; name: string; settings: Settings; onClose: () => void }) {
  const before = settings.logSourceRetentionDays?.[source]
  const [which, setWhich] = useState<"general" | "own">(before ? "own" : "general")
  const [typed, setTyped] = useState(String(before ?? general(settings)))
  const days = wholeDays(typed, settings.maxRetentionDays)
  const save = useSaveSetting("log-source-retention", { failed: "Couldn't save the retention" })
  const next = which === "general" ? null : days
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (next !== undefined) save.mutate({ logSourceRetentionDays: { [source]: next } }, { onSuccess: onClose })
  }
  const shorter = (next ?? general(settings)) < (before ?? general(settings))
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <DialogTitle>How long to keep the lines of {name}</DialogTitle>
      <DialogDescription>Lines go a whole day at a time, in days of UTC.</DialogDescription>
      <RadioGroup aria-label="How long" value={which} onValueChange={(v) => setWhich(v as typeof which)} className="gap-3">
        <RadioCard id="keep-general" value="general" title="As long as other logs">
          {daysText(general(settings))} now.
        </RadioCard>
        <RadioCard id="keep-own" value="own" title="Its own time">
          Shorter or longer than other logs.
        </RadioCard>
      </RadioGroup>
      {which === "own" && (
        <DaysField id="keep-days" label="Days" value={typed} onChange={setTyped} error={days ? undefined : `Enter whole days, 1 to ${settings.maxRetentionDays}.`} />
      )}
      {shorter && next !== undefined && <p className="text-sm">Older lines are deleted within ten minutes. They can't be brought back.</p>}
      <FormError error={save.error} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" disabled={next === undefined || (next ?? undefined) === before || save.isPending}>
          Save
        </Button>
      </div>
    </form>
  )
}
