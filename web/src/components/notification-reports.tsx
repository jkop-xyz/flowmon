import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowDown, ArrowUp, CalendarClock, Eye, Pencil, Plus, Send, Trash2, X } from "lucide-react"
import { useState, type FormEvent } from "react"

import { ChannelPicker } from "@/components/notification-pickers"
import { EmptyState, Field, FormActions, FormError, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Switch } from "@/components/ui/switch"
import {
  createReport,
  deleteReport,
  fetchNotificationUsers,
  fetchReports,
  fetchReportSections,
  previewReport,
  sendReportNow,
  sharedChannels,
  updateReport,
  userRecipient,
  type Channel,
  type NotificationUser,
  type Report,
  type ReportFrequency,
  type ReportInput,
  type ReportPreview,
  type ReportSection,
} from "@/lib/api"
import { formatDateTime } from "@/lib/format"
import { cn } from "@/lib/utils"

const reportsKey = ["notification-reports"]

const weekdays = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"]

const frequencies: { value: ReportFrequency; label: string; covers: string }[] = [
  { value: "daily", label: "Every day", covers: "the day before" },
  { value: "weekly", label: "Every week", covers: "the 7 days before" },
  { value: "monthly", label: "Every month, on the 1st", covers: "the month before" },
]

const blank = (channels: Channel[]): ReportInput => ({
  name: "",
  enabled: true,
  frequency: "weekly",
  weekday: 1,
  at: "08:00",
  sections: ["wan", "devices", "new"],
  recipients: channels.filter((c) => c.enabled).map((c) => c.id),
  title: "",
  intro: "",
})

const inputOf = (r: Report): ReportInput => ({
  name: r.name,
  enabled: r.enabled,
  frequency: r.frequency,
  weekday: r.weekday,
  at: r.at,
  sections: r.sections,
  recipients: r.recipients,
  title: r.title,
  intro: r.intro,
})

/** The Report as the user would receive it, in a sandboxed frame (email) and as the Markdown chat Channels get. */
function PreviewPane({ preview }: { preview: ReportPreview }) {
  const [view, setView] = useState<"email" | "chat">("email")
  return (
    <div className="flex flex-col gap-2" data-testid="report-preview">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="min-w-0 text-sm font-medium">
          {preview.title}
          <span className="block text-xs font-normal text-muted-foreground">
            {formatDateTime(preview.from)} to {formatDateTime(preview.to)}
          </span>
        </p>
        <div role="group" aria-label="Preview as" className="flex gap-1">
          {(["email", "chat"] as const).map((v) => (
            <Button key={v} type="button" size="sm" variant={view === v ? "secondary" : "ghost"} aria-pressed={view === v} onClick={() => setView(v)}>
              {v === "email" ? "Email" : "Chat"}
            </Button>
          ))}
        </div>
      </div>
      {view === "email" ? (
        <iframe title="Email preview" sandbox="" srcDoc={preview.html} className="h-[28rem] w-full rounded-lg border bg-white" />
      ) : (
        <pre className="max-h-[28rem] overflow-auto whitespace-pre-wrap rounded-lg border bg-muted/40 p-3 text-xs">{preview.markdown}</pre>
      )}
    </div>
  )
}

/** Chooses and orders the sections: the chosen ones in order, with the others to add. */
function SectionPicker({ all, chosen, onChange }: { all: ReportSection[]; chosen: string[]; onChange: (s: string[]) => void }) {
  const byId = new Map(all.map((s) => [s.id, s]))
  const move = (i: number, d: number) => {
    const next = [...chosen]
    ;[next[i], next[i + d]] = [next[i + d], next[i]]
    onChange(next)
  }
  return (
    <div className="flex flex-col gap-2">
      <span className="text-sm font-medium" id="report-sections">
        Sections, in this order
      </span>
      <ol aria-labelledby="report-sections" className="flex flex-col gap-1">
        {chosen.map((id, i) => (
          <li key={id} className="flex items-center gap-1 rounded-lg border px-2 py-1 text-sm">
            <span className="min-w-0 flex-1 truncate">{byId.get(id)?.name ?? id}</span>
            <Button type="button" size="icon-sm" variant="ghost" aria-label={`Move ${byId.get(id)?.name} up`} disabled={i === 0} onClick={() => move(i, -1)}>
              <ArrowUp />
            </Button>
            <Button type="button" size="icon-sm" variant="ghost" aria-label={`Move ${byId.get(id)?.name} down`} disabled={i === chosen.length - 1} onClick={() => move(i, 1)}>
              <ArrowDown />
            </Button>
            <Button type="button" size="icon-sm" variant="ghost" aria-label={`Remove ${byId.get(id)?.name}`} onClick={() => onChange(chosen.filter((c) => c !== id))}>
              <X />
            </Button>
          </li>
        ))}
      </ol>
      {all.filter((s) => !chosen.includes(s.id)).length > 0 && (
        <div className="flex flex-wrap gap-2">
          {all
            .filter((s) => !chosen.includes(s.id))
            .map((s) => (
              <Button key={s.id} type="button" size="sm" variant="outline" title={s.help} onClick={() => onChange([...chosen, s.id])}>
                <Plus />
                {s.name}
              </Button>
            ))}
        </div>
      )}
    </div>
  )
}

function ReportForm({
  report,
  channels,
  sections,
  onClose,
  onSaved,
}: {
  report?: Report
  channels: Channel[]
  sections: ReportSection[]
  onClose: () => void
  onSaved: () => void
}) {
  const [v, setV] = useState<ReportInput>(() => (report ? inputOf(report) : blank(channels)))
  const preview = useMutation({ mutationFn: () => previewReport(v) })
  const save = useMutation({
    mutationFn: () => (report ? updateReport(report.id, v) : createReport(v)),
    onSuccess: () => {
      onSaved()
      onClose()
    },
  })
  const set = (patch: Partial<ReportInput>) => {
    preview.reset()
    setV({ ...v, ...patch })
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate()
  }
  const freq = frequencies.find((f) => f.value === v.frequency)!
  return (
    <form onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
        <Field id="report-name" label="Name">
          <Input id="report-name" value={v.name} maxLength={80} placeholder="e.g. Weekly summary" autoComplete="off" onChange={(e) => set({ name: e.target.value })} />
        </Field>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field id="report-frequency" label="Sent" hint={`Covers ${freq.covers}, on the server's clock.`}>
            <Select value={v.frequency} onValueChange={(f) => set({ frequency: f as ReportFrequency })}>
              <SelectTrigger id="report-frequency" className="w-full">
                <SelectValue>{freq.label}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {frequencies.map((f) => (
                  <SelectItem key={f.value} value={f.value}>
                    {f.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
          <Field id="report-at" label="At">
            <Input id="report-at" type="time" required value={v.at} onChange={(e) => set({ at: e.target.value })} />
          </Field>
          {v.frequency === "weekly" && (
            <Field id="report-weekday" label="On">
              <Select value={String(v.weekday)} onValueChange={(d) => set({ weekday: Number(d) })}>
                <SelectTrigger id="report-weekday" className="w-full">
                  <SelectValue>{weekdays[v.weekday]}</SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {weekdays.map((d, i) => (
                    <SelectItem key={d} value={String(i)}>
                      {d}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
          )}
        </div>
        <SectionPicker all={sections} chosen={v.sections} onChange={(s) => set({ sections: s })} />
        <ChannelPicker id="report" channels={channels} chosen={v.recipients} onChange={(r) => set({ recipients: r })} />
        <details className="rounded-lg border p-3 text-sm">
          <summary className="cursor-pointer font-medium">Wording</summary>
          <div className="mt-3 flex flex-col gap-3">
            <Field id="report-title" label="Title" hint="A Message Template, as for a Rule. Placeholders: .Name, .Period, .From, .To, .Frequency. Empty keeps “{{.Name}}: {{.Period}}”.">
              <Input id="report-title" value={v.title} placeholder="{{.Name}}: {{.Period}}" autoComplete="off" onChange={(e) => set({ title: e.target.value })} />
            </Field>
            <Field id="report-intro" label="Intro" hint="A line of Markdown before the first section. Empty has none.">
              <Input id="report-intro" value={v.intro} autoComplete="off" onChange={(e) => set({ intro: e.target.value })} />
            </Field>
          </div>
        </details>
        {preview.data && <PreviewPane preview={preview.data} />}
        {preview.isError && (
          <Alert variant="destructive">
            <AlertDescription>{preview.error.message}</AlertDescription>
          </Alert>
        )}
        <FormError error={save.error} />
      </div>
      <div className="border-t p-4">
        <FormActions>
          <Button type="button" variant="outline" disabled={preview.isPending} onClick={() => preview.mutate()}>
            <Eye />
            {preview.isPending ? "Writing…" : "Preview"}
          </Button>
          <Button type="submit" disabled={save.isPending}>
            {report ? "Save" : "Add Report"}
          </Button>
        </FormActions>
      </div>
    </form>
  )
}

function ReportCard({
  report,
  channels,
  users,
  now,
  save,
  saving,
  onEdit,
  onDelete,
  onChanged,
}: {
  report: Report
  channels: Channel[]
  users: NotificationUser[]
  now: number
  save: (r: ReportInput) => void
  saving: boolean
  onEdit: () => void
  onDelete: () => void
  onChanged: () => void
}) {
  const send = useMutation({ mutationFn: () => sendReportNow(report.id), onSuccess: onChanged })
  const names = report.recipients.map((id) =>
    id.startsWith("user:") ? (users.find((u) => userRecipient(u.id) === id)?.username ?? "a deleted user") : (channels.find((c) => c.id === id)?.name ?? "Deleted channel"),
  )
  return (
    <li className={cn("flex flex-col gap-3 rounded-xl border bg-card p-4 text-card-foreground", !report.enabled && "opacity-80")}>
      <div className="flex items-start gap-3">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{report.name}</span>
            {!report.enabled && <Badge variant="outline">Off</Badge>}
          </div>
          <p className="text-sm text-muted-foreground">
            {report.schedule}, covering {frequencies.find((f) => f.value === report.frequency)?.covers}. To {names.length ? names.join(", ") : "nobody yet"}.
          </p>
          <p className="text-xs text-muted-foreground">
            {report.next ? <>Next: {formatDateTime(report.next)}. </> : null}
            {report.lastRun ? (
              <>
                Last: <TimeAgo iso={report.lastRun.started} now={now} />, for {formatDateTime(report.lastRun.from)} to {formatDateTime(report.lastRun.to)}.
              </>
            ) : (
              "Not sent yet."
            )}
          </p>
        </div>
        <label className="flex shrink-0 items-center gap-2 text-sm">
          <Switch checked={report.enabled} disabled={saving} onCheckedChange={(enabled) => save({ ...inputOf(report), enabled })} aria-label={`${report.name} is on`} />
          <span className="sr-only sm:not-sr-only">{report.enabled ? "On" : "Off"}</span>
        </label>
      </div>
      {report.problem && (
        <Alert variant="warning">
          <AlertDescription>{report.problem}</AlertDescription>
        </Alert>
      )}
      {report.lastRun?.items.some((i) => i.state !== "sent") && (
        <ul className="flex flex-col gap-1 text-sm">
          {report.lastRun.items
            .filter((i) => i.state !== "sent")
            .map((i) => (
              <li key={`${i.channel}:${i.user ?? ""}`} className={i.state === "suppressed" ? "text-muted-foreground" : "text-destructive"}>
                {i.channelName}: {i.state === "pending" ? "will try again" : i.state === "suppressed" ? "not sent" : "failed"}
                {i.error ? `, ${i.error}` : ""}
              </li>
            ))}
        </ul>
      )}
      {send.data && (
        <ul className="flex flex-col gap-1 text-sm" data-testid="send-result">
          {send.data.map((r) => (
            <li key={`${r.channel}:${r.channelName}`} className={r.ok ? "text-muted-foreground" : "text-destructive"}>
              {r.channelName}: {r.ok ? "sent" : r.message}
            </li>
          ))}
        </ul>
      )}
      {send.isError && (
        <Alert variant="destructive">
          <AlertDescription>{send.error.message}</AlertDescription>
        </Alert>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="outline" disabled={send.isPending || report.recipients.length === 0} onClick={() => send.mutate()}>
          <Send />
          {send.isPending ? "Sending…" : "Send now"}
        </Button>
        <Button size="sm" variant="outline" onClick={onEdit}>
          <Pencil />
          Edit
        </Button>
        <Button size="sm" variant="ghost" className="text-destructive" aria-label={`Delete ${report.name}`} onClick={onDelete}>
          <Trash2 />
          Delete
        </Button>
      </div>
    </li>
  )
}

/**
 * The Reports tab: scheduled summaries, each with its schedule, when it was last sent and
 * what became of it for each Channel. Send now sends the last complete period once, to
 * try a Report out. Wrapped in a WriteGate by the page.
 */
export function ReportsTab() {
  const queryClient = useQueryClient()
  const reports = useQuery({ queryKey: reportsKey, queryFn: ({ signal }) => fetchReports(signal), refetchInterval: 30_000 })
  const channels = useQuery({ queryKey: ["notification-channels"], queryFn: ({ signal }) => sharedChannels.list(signal) })
  const users = useQuery({ queryKey: ["notification-users"], queryFn: ({ signal }) => fetchNotificationUsers(signal) })
  const sections = useQuery({ queryKey: ["report-sections"], queryFn: ({ signal }) => fetchReportSections(signal), staleTime: Infinity })
  // "new", a Report's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  const refresh = () => void queryClient.invalidateQueries({ queryKey: reportsKey })
  const remove = useMutation({ mutationFn: (id: string) => deleteReport(id), onSuccess: refresh })
  const save = useMutation({ mutationFn: ({ id, r }: { id: string; r: ReportInput }) => updateReport(id, r), onSuccess: refresh })

  if (reports.isPending || channels.isPending || users.isPending || sections.isPending) return <SectionSkeleton rows={2} />
  if (reports.isError) return <QueryError title="Couldn't load the Reports" error={reports.error} />
  if (channels.isError) return <QueryError title="Couldn't load the Channels" error={channels.error} />
  if (users.isError) return <QueryError title="Couldn't load the users" error={users.error} />
  if (sections.isError) return <QueryError title="Couldn't load the sections" error={sections.error} />
  const edited = reports.data.find((r) => r.id === editing)
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:items-center">
        <p className="max-w-prose text-sm text-muted-foreground">
          A summary that arrives on a schedule, such as last week's WAN usage and the busiest Devices every Monday morning. Email gets the full Report with a
          chart; other Channels get a short version with a link to the period in Flowmon.
        </p>
        <Button size="sm" className="shrink-0" onClick={() => setEditing("new")}>
          <Plus />
          New Report
        </Button>
      </div>
      {(save.isError || remove.isError) && (
        <Alert variant="destructive">
          <AlertDescription>{(save.error ?? remove.error)?.message}</AlertDescription>
        </Alert>
      )}
      {reports.data.length === 0 ? (
        <EmptyState icon={CalendarClock} title="No Reports yet">
          <p>Add one to get a summary by email or chat without opening Flowmon.</p>
        </EmptyState>
      ) : (
        <ul className="flex flex-col gap-3">
          {reports.data.map((r) => (
            <ReportCard
              key={r.id}
              report={r}
              channels={channels.data}
              users={users.data}
              now={reports.dataUpdatedAt}
              saving={save.isPending && save.variables?.id === r.id}
              save={(input) => save.mutate({ id: r.id, r: input })}
              onEdit={() => setEditing(r.id)}
              onChanged={refresh}
              onDelete={() => {
                if (confirm(`Delete the Report “${r.name}”?`)) remove.mutate(r.id)
              }}
            />
          ))}
        </ul>
      )}
      <Sheet open={editing !== null && (editing === "new" || !!edited)} onOpenChange={(o) => !o && setEditing(null)}>
        <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-xl">
          <SheetHeader>
            <SheetTitle>{edited ? "Edit Report" : "New Report"}</SheetTitle>
            <SheetDescription>{edited ? edited.schedule : "What to send, when, and to whom."}</SheetDescription>
          </SheetHeader>
          {editing !== null && (
            <ReportForm
              key={editing}
              report={edited}
              channels={channels.data}
              sections={sections.data}
              onClose={() => setEditing(null)}
              onSaved={refresh}
            />
          )}
        </SheetContent>
      </Sheet>
    </div>
  )
}
