import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowDown, ArrowUp, CalendarClock, Eye, Pencil, Plus, Send, Trash2, X } from "lucide-react"
import { useState, type FormEvent } from "react"

import { AddButton } from "@/components/add-button"
import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { Diagnosis } from "@/components/diagnosis"
import { Status } from "@/components/status"
import { useCan } from "@/hooks/use-can"
import { statusWords, type Tone } from "@/lib/status"
import { ChannelPicker } from "@/components/notification-pickers"
import { EmptyState, Field, FormActions, FormError, QueryError, SectionSkeleton, TimeAgo, Section } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { GuardedSheet } from "@/components/guarded-sheet"
import { RefreshError } from "@/components/refresh-error"
import { useDraft } from "@/hooks/use-draft"
import { SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Switch } from "@/components/ui/switch"
import { useConfirm } from "@/hooks/use-confirm"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { useSaveMutation } from "@/lib/query-client"
import {
  createReport,
  deleteReport,
  previewReport,
  sendReportNow,
  updateReport,
  userRecipient,
  type Channel,
  type NotificationUser,
  type Report,
  type ReportFrequency,
  type ReportInput,
  type ReportPreview,
  type ReportSection,
  type ReportSendResult,
} from "@/lib/api"
import { formatDateTime } from "@/lib/format"
import { notificationChannelsQuery, notificationReportsQuery, notificationUsersQuery, reportSectionsQuery } from "@/lib/queries"
import { withSaved } from "@/lib/saved"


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
        <pre
          tabIndex={0}
          aria-label="Chat preview"
          className="max-h-[28rem] overflow-auto whitespace-pre-wrap rounded-lg border bg-muted/40 p-3 text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {preview.markdown}
        </pre>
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
  onSaved: (saved: Report) => void
}) {
  const [v, setV] = useState<ReportInput>(() => (report ? inputOf(report) : blank(channels)))
  const preview = useMutation({ mutationFn: () => previewReport(v) })
  const save = useSaveMutation({
    mutationFn: () => (report ? updateReport(report.id, v) : createReport(v)),
    onSuccess: (saved) => {
      onSaved(saved)
      onClose()
    },
  }, { success: report ? `${v.name.trim()} saved.` : `${v.name.trim()} added.`, failed: "Couldn't save the Report" })
  const cancel = useDraft(v)
  const { errors, check, clear } = useFieldErrors({ name: "report-name", at: "report-at" })
  const set = (patch: Partial<ReportInput>) => {
    preview.reset()
    setV({ ...v, ...patch })
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (check({ name: missing(v.name, "Name the Report."), at: !v.at && "Pick the time of day it is sent." })) save.mutate()
  }
  const freq = frequencies.find((f) => f.value === v.frequency)!
  return (
    <form onSubmit={submit} noValidate className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
        <Field id="report-name" label="Name" error={errors.name}>
          <Input
            id="report-name"
            value={v.name}
            maxLength={80}
            placeholder="e.g. Weekly summary"
            autoComplete="off"
            onChange={(e) => {
              set({ name: e.target.value })
              clear("name")
            }}
            {...invalid("report-name", errors.name)}
          />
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
          <Field id="report-at" label="At" error={errors.at}>
            <Input
              id="report-at"
              type="time"
              value={v.at}
              onChange={(e) => {
                set({ at: e.target.value })
                clear("at")
              }}
              {...invalid("report-at", errors.at)}
            />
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
          <Button type="button" variant="ghost" onClick={cancel}>
            Cancel
          </Button>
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

/**
 * A Report as a row: its schedule and recipients on the summary, with its on switch. It opens by
 * itself when its last send failed, it can't send, or it sends to nobody.
 */
function ReportRow({
  report,
  channels,
  users,
  now,
  save,
  saving,
  error,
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
  /** Why the last change to this Report didn't save; it shows on the card. */
  error?: string
  onEdit: () => void
  onDelete: () => void
  onChanged: () => void
}) {
  const send = useSaveMutation({
    mutationFn: () => sendReportNow(report.id),
    onSuccess: onChanged,
  }, { success: `${report.name} sent.`, problem: (_v, results) => unsent(report.name, results), failed: "Couldn't send the Report", show: reportRowId(report.id) })
  const canWrite = useCan("rules:write")
  const names = report.recipients.map((id) =>
    id.startsWith("user:") ? (users.find((u) => userRecipient(u.id) === id)?.username ?? "a deleted user") : (channels.find((c) => c.id === id)?.name ?? "Deleted channel"),
  )
  const to = names.length === 0 ? "Nobody" : names.length > 2 ? `${names.slice(0, 2).join(", ")} +${names.length - 2}` : names.join(", ")
  const failed = report.lastRun?.items.some((i) => i.state === "failed")
  const state: { tone: Tone; word: string; detail: string } = !report.enabled
    ? { tone: "idle", word: statusWords.off.word, detail: report.schedule }
    : failed
      ? { tone: "failing", word: "Last send failed", detail: report.schedule }
      : report.problem
        ? { tone: "warning", word: "Can't send", detail: report.schedule }
        : names.length === 0
          ? { tone: "warning", word: "Sends to nobody", detail: report.schedule }
          : { tone: "ok", word: report.schedule, detail: to }
  return (
    <CollapsibleRow
      id={reportRowId(report.id)}
      title={report.name}
      summary={<Status tone={state.tone} label={state.word} detail={state.detail} />}
      action={
        canWrite && (
          <Switch checked={report.enabled} disabled={saving} onCheckedChange={(enabled) => save({ ...inputOf(report), enabled })} aria-label={`${report.name} is on`} />
        )
      }
      attention={(report.enabled && (state.tone === "failing" || state.tone === "warning")) || !!error}
    >
      <p className="text-sm text-muted-foreground">
        {report.schedule}, covering {frequencies.find((f) => f.value === report.frequency)?.covers}. To {names.length ? names.join(", ") : "nobody yet"}.{" "}
        {report.next ? <>Next: {formatDateTime(report.next)}. </> : null}
        {report.lastRun ? (
          <>
            Last: <TimeAgo iso={report.lastRun.started} now={now} />, for {formatDateTime(report.lastRun.from)} to {formatDateTime(report.lastRun.to)}.
          </>
        ) : (
          "Not sent yet."
        )}
      </p>
      {report.problem && (
        <Alert variant="warning">
          <AlertDescription>{report.problem}</AlertDescription>
        </Alert>
      )}
      {error && (
        <Alert variant="destructive" role="note">
          <AlertDescription>Didn't save: {error}. It is back as it was.</AlertDescription>
        </Alert>
      )}
      {report.lastRun?.items.some((i) => i.state !== "sent") && (
        <ul className="flex flex-col gap-1 text-sm">
          {report.lastRun.items
            .filter((i) => i.state !== "sent")
            .map((i) => (
              <li key={`${i.channel}:${i.user ?? ""}`} className={i.state === "suppressed" ? "text-muted-foreground" : "text-destructive"}>
                {i.channelName}: {i.state === "pending" ? "will try again" : i.state === "suppressed" ? "not sent" : "failed"}
                {i.state === "suppressed" ? (i.error ? `, ${i.error}` : "") : i.diagnosis && <>. <Diagnosis diagnosis={i.diagnosis} compact /></>}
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
        <Alert variant="destructive" role="note">
          <AlertDescription>{send.error.message}</AlertDescription>
        </Alert>
      )}
      {canWrite && (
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
      )}
    </CollapsibleRow>
  )
}

/** What Send now says when a message didn't go out; the row lists each one with its reason. */
function unsent(name: string, results: ReportSendResult[]) {
  const failed = results.filter((r) => !r.ok)
  if (failed.length === 0) return undefined
  if (results.length === 1) return `${name} wasn't sent to ${failed[0].channelName}: ${failed[0].message}`
  if (failed.length === results.length) return `${name} wasn't sent: all ${results.length} messages failed.`
  return `${name} was sent, but not to ${failed.map((r) => r.channelName).join(", ")}.`
}

/** The anchor of a Report's row; an error toast's Show goes to it. */
const reportRowId = (id: string) => `report-${id}`

/**
 * The Reports tab: scheduled summaries, each with its schedule, when it was last sent and
 * what became of it for each Channel. Send now sends the last complete period once, to
 * try a Report out.
 */
export function ReportsTab() {
  const queryClient = useQueryClient()
  const canWrite = useCan("rules:write")
  const reports = useQuery(notificationReportsQuery())
  const channels = useQuery(notificationChannelsQuery())
  const users = useQuery(notificationUsersQuery())
  const sections = useQuery(reportSectionsQuery())
  // "new", a Report's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  const refresh = (saved?: Report) => {
    const { queryKey } = notificationReportsQuery()
    if (saved) queryClient.setQueryData(queryKey, (old) => withSaved(old, saved))
    void queryClient.invalidateQueries({ queryKey })
  }
  const confirm = useConfirm()
  const remove = useSaveMutation({
    mutationFn: (r: Report) => deleteReport(r.id),
    onSuccess: () => refresh(),
  }, { success: (r) => `${r.name} deleted.`, failed: "Couldn't delete the Report" })
  type Change = { report: Report; input: ReportInput }
  const save = useSaveMutation({
    mutationFn: ({ report, input }: Change) => updateReport(report.id, input),
    onSuccess: refresh,
  }, {
    success: (c) => `${c.report.name} is ${c.input.enabled ? "on" : "off"}.`,
    undo: async (c) => {
      // Only "on" or "off" goes back; a rename or a new time since stays.
      const now = queryClient.getQueryData<Report[]>(notificationReportsQuery().queryKey)?.find((r) => r.id === c.report.id) ?? c.report
      refresh(await updateReport(c.report.id, { ...inputOf(now), enabled: c.report.enabled }))
    },
    failed: "Couldn't save the Report",
    show: (c) => reportRowId(c.report.id),
  })

  if (reports.isPending || channels.isPending || users.isPending || sections.isPending) return <SectionSkeleton rows={2} />
  if (reports.isLoadingError) return <QueryError title="Couldn't load the Reports" error={reports.error} />
  if (channels.isLoadingError) return <QueryError title="Couldn't load the Channels" error={channels.error} />
  if (users.isLoadingError) return <QueryError title="Couldn't load the users" error={users.error} />
  if (sections.isLoadingError) return <QueryError title="Couldn't load the sections" error={sections.error} />
  const edited = reports.data.find((r) => r.id === editing)
  return (
    <div className="flex flex-col gap-4">
      <RefreshError what="the Reports" query={[reports, channels, users, sections]} />
      <Section
        description="A summary that arrives on a schedule, such as last week's WAN usage."
        hintLabel="Reports"
        hint="Another example is the busiest Devices every Monday morning. Email gets the full Report with a chart; other Channels get a short version with a link to the period in Flowmon."
        action={canWrite && <AddButton noun="Report" onClick={() => setEditing("new")} />}
      />
      {remove.isError && (
        <Alert variant="destructive" role="note">
          <AlertDescription>{remove.error.message}</AlertDescription>
        </Alert>
      )}
      {reports.data.length === 0 ? (
        <EmptyState icon={CalendarClock} title="No Reports yet">
          <p>Add one to get a summary by email or chat without opening Flowmon.</p>
        </EmptyState>
      ) : (
        <RowList>
          {reports.data.map((r) => (
            <ReportRow
              key={r.id}
              report={r}
              channels={channels.data}
              users={users.data}
              now={reports.dataUpdatedAt}
              saving={save.isPending && save.variables?.report.id === r.id}
              error={save.isError && save.variables?.report.id === r.id ? save.error.message : undefined}
              save={(input) => save.mutate({ report: r, input })}
              onEdit={() => setEditing(r.id)}
              onChanged={refresh}
              onDelete={async () => {
                const ok = await confirm({
                  title: `Delete the Report “${r.name}”?`,
                  body: <p>It stops being sent. Reports already sent stay where they arrived.</p>,
                  confirmLabel: "Delete Report",
                  destructive: true,
                })
                if (ok) remove.mutate(r)
              }}
            />
          ))}
        </RowList>
      )}
      <GuardedSheet thing="Report" open={editing !== null && (editing === "new" || !!edited)} onClose={() => setEditing(null)}>
        <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-xl">
          <SheetHeader>
            <SheetTitle>{edited ? "Edit Report" : "Add Report"}</SheetTitle>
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
      </GuardedSheet>
    </div>
  )
}
