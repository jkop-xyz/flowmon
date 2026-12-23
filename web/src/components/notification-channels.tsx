import { Link } from "@/components/link"
import { eventDigestQuery } from "@/lib/queries"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Bell, CircleCheck, Send, Trash2 } from "lucide-react"
import { useRef, useState, type FormEvent } from "react"

import { AddButton } from "@/components/add-button"
import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { Diagnosis, TestOutcome } from "@/components/diagnosis"
import { KindEnabled, KindFields, KindName } from "@/components/kind-form"
import { fixField, useKindForm, type KindDraft } from "@/lib/kind-form"
import { Status } from "@/components/status"
import { focusField, type DiagnosisFixes, type FixSetting } from "@/lib/diagnosis"
import { EmptyState, Field, FormActions, FormError, QueryError, SectionSkeleton, TimeAgo, Section, WriteGate } from "@/components/page"
import { GuardedSheet } from "@/components/guarded-sheet"
import { RefreshError } from "@/components/refresh-error"
import { useDraft } from "@/hooks/use-draft"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { useSaveMutation } from "@/lib/query-client"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Switch } from "@/components/ui/switch"
import {
  saveUserEmailChannel,
  sharedChannels,
  type Channel,
  type ChannelApi,
  type ChannelInput,
  type ChannelKind,
} from "@/lib/api"
import { channelHealth, latestDeliveries } from "@/lib/attention"
import { inputOf, target } from "@/lib/channels"
import { statusWords } from "@/lib/status"
import { withSaved } from "@/lib/saved"
import { channelKindsQuery, notificationChannelsQuery, notificationReportsQuery, notificationRulesQuery, settingsQuery, userEmailChannelQuery } from "@/lib/queries"


/** The element an error toast's Show goes to. */
const channelRowId = (id: string) => `channel-${id}`

/**
 * The Channels tab: every Channel with its on switch and last test, and a sheet to add or edit one.
 * Someone who can change neither Rules nor Channels sees only which Channels there are.
 */
export function ChannelsTab() {
  const queryClient = useQueryClient()
  const canChannels = useCan("channels:write")
  const canRules = useCan("rules:write")
  const full = canChannels || canRules
  const channels = useQuery(notificationChannelsQuery())
  const kinds = useQuery(channelKindsQuery())
  const settings = useQuery(settingsQuery())
  // Who uses each Channel, and its latest message, for the rows' summaries. Either may be refused or
  // fail; the rows then say less.
  const rules = useQuery(notificationRulesQuery(full))
  const reports = useQuery(notificationReportsQuery(full))
  const events = useQuery(eventDigestQuery(full))
  // "new", a Channel's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  // The setting a fix opened the sheet at.
  const [focus, setFocus] = useState<FixSetting>()
  // Counts the sheet's openings, so each starts afresh.
  const [opening, setOpening] = useState(0)
  const edit = (id: string | null, at?: FixSetting) => {
    setEditing(id)
    setFocus(at)
    setOpening((n) => n + 1)
  }
  const refresh = (saved?: Channel) => {
    const { queryKey } = notificationChannelsQuery()
    if (saved) queryClient.setQueryData(queryKey, (old) => withSaved(old, saved))
    void queryClient.invalidateQueries({ queryKey })
  }
  const toggle = useSaveMutation({
    mutationFn: (c: Channel) => sharedChannels.update(c.id, inputOf(c, !c.enabled)),
    onSuccess: refresh,
  }, {
    success: (c) => `${c.name} is ${c.enabled ? "off" : "on"}.`,
    undo: async (c) => {
      // Only "on" or "off" goes back; a rename or a new address since stays.
      const now = queryClient.getQueryData<Channel[]>(notificationChannelsQuery().queryKey)?.find((x) => x.id === c.id) ?? c
      refresh(await sharedChannels.update(c.id, inputOf(now, c.enabled)))
    },
    failed: "Couldn't change the Channel",
    show: (c) => channelRowId(c.id),
  })
  const test = useMutation({ mutationFn: (c: Channel) => sharedChannels.test(c.id), onSettled: () => refresh() })

  if (channels.isPending || kinds.isPending) return <SectionSkeleton rows={3} />
  if (channels.isLoadingError) return <QueryError title="Couldn't load the Channels" error={channels.error} />
  if (kinds.isLoadingError) return <QueryError title="Couldn't load the kinds of Channel" error={kinds.error} />
  const now = channels.dataUpdatedAt
  const editChannel = channels.data.find((c) => c.id === editing)
  const publicUrlMissing = settings.data && !settings.data.publicUrl.value
  const deliveries = latestDeliveries(events.data)
  const usedBy = (id: string) => {
    if (!rules.data && !reports.data) return undefined
    const n = (rules.data ?? []).filter((r) => r.recipients.includes(id)).length
    const m = (reports.data ?? []).filter((r) => r.recipients.includes(id)).length
    const parts = [n > 0 && plural(n, "Rule"), m > 0 && plural(m, "Report")].filter(Boolean)
    return parts.length ? `used by ${parts.join(", ")}` : "used by nothing"
  }

  return (
    <div className="flex flex-col gap-4">
      <RefreshError what="the Channels" query={[channels, kinds]} />
      <Section
        description="Where messages go."
        hintLabel="Channels"
        hint="Each Channel has its own Send test button, so you know it works before a Rule needs it."
        action={canChannels && <AddButton noun="Channel" onClick={() => edit("new")} />}
      />
      {publicUrlMissing && (
        <p className="text-sm text-muted-foreground">
          No Public URL is set, so messages go without links.{" "}
          <Link to="/settings#public-url" className="underline underline-offset-4">
            Set it in Settings
          </Link>
          .
        </p>
      )}
      {channels.data.length === 0 ? (
        <EmptyState
          icon={Bell}
          title="No Channels yet"
          action={canChannels && <AddButton noun="Channel" onClick={() => edit("new")} />}
        >
          <p>Add an ntfy topic or a webhook, then send it a test message.</p>
        </EmptyState>
      ) : (
        <RowList>
          {channels.data.map((c) => (
            <ChannelRow
              key={c.id}
              channel={c}
              health={channelHealth(c, deliveries.get(c.id))}
              usedBy={usedBy(c.id)}
              full={full}
              now={now}
              toggling={toggle.isPending}
              toggleError={toggle.isError && toggle.variables?.id === c.id ? toggle.error.message : undefined}
              onToggle={() => toggle.mutate(c)}
              sending={test.isPending && test.variables?.id === c.id}
              onTest={() => test.mutate(c)}
              testBusy={test.isPending}
              onEdit={canChannels ? (at) => edit(c.id, at) : undefined}
            />
          ))}
        </RowList>
      )}
      <FormError error={test.error} />
      <WriteGate permission="channels:write">
        <UserEmailChannel channels={channels.data} />
      </WriteGate>
      <ChannelSheet
        key={opening}
        api={sharedChannels}
        kinds={kinds.data}
        channel={editChannel}
        open={editing !== null && (editing === "new" || !!editChannel)}
        focus={focus}
        onClose={() => edit(null)}
        onSaved={refresh}
        onAdded={setEditing}
      />
    </div>
  )
}

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`

/**
 * A Channel as a row: on its summary the state of its latest test or message, its kind and who uses
 * it, with its on switch. It opens by itself while it can't deliver, at the diagnosis and fixes.
 * Someone who can change neither Rules nor Channels sees only the summary.
 */
function ChannelRow({
  channel: c,
  health,
  usedBy,
  full,
  now,
  toggling,
  toggleError,
  onToggle,
  sending,
  testBusy,
  onTest,
  onEdit,
}: {
  channel: Channel
  health: ReturnType<typeof channelHealth>
  usedBy?: string
  full: boolean
  now: number
  toggling: boolean
  /** Why turning it on or off didn't save. */
  toggleError?: string
  onToggle: () => void
  sending: boolean
  testBusy: boolean
  onTest: () => void
  /** For someone who may edit the Channel; `at` is the setting a fix goes to. */
  onEdit?: (at?: FixSetting) => void
}) {
  const failing = c.enabled && health.failed
  const at = health.delivery ? new Date(health.delivery.at).toISOString() : (c.lastTest?.at ?? c.testedAt)
  const state = !c.enabled
    ? { tone: "idle" as const, word: statusWords.off.word }
    : health.by === "problem"
      ? { tone: "failing" as const, word: "Can't send" }
      : health.by === "send"
        ? health.failed
          ? { tone: "failing" as const, word: "Last send failed" }
          : { tone: "ok" as const, word: "Sent" }
        : health.by === "test"
          ? health.failed
            ? { tone: "failing" as const, word: "Test failed" }
            : { tone: "ok" as const, word: "Test sent" }
          : { tone: "idle" as const, word: "Not tested" }
  return (
    <CollapsibleRow
      id={channelRowId(c.id)}
      title={c.name}
      summary={
        <Status
          tone={state.tone}
          label={
            <>
              {state.word}
              {at && c.enabled && health.by !== "problem" && (
                <>
                  {" "}
                  <TimeAgo iso={at} now={now} />
                </>
              )}
            </>
          }
          detail={[c.kindName, usedBy].filter(Boolean).join(" · ")}
        />
      }
      action={
        onEdit && (
          <Switch checked={c.enabled} disabled={toggling || !!c.problem} onCheckedChange={onToggle} aria-label={`${c.name} is on`} />
        )
      }
      attention={failing || !!toggleError}
    >
      {!full ? (
        <p className="text-sm text-muted-foreground">
          A {c.kindName} Channel. Where it sends and what it answered are for those who can change Channels or Rules.
        </p>
      ) : (
        <>
          <p className="truncate font-mono text-xs text-muted-foreground" title={target(c)}>
            {target(c)}
          </p>
          {c.problem && (
            <Alert variant="warning">
              <AlertDescription>
                      <Diagnosis compact diagnosis={c.problem} />
                    </AlertDescription>
            </Alert>
          )}
          {toggleError && (
            <Alert variant="destructive" role="note">
              <AlertDescription>Didn't save: {toggleError}. It is back as it was.</AlertDescription>
            </Alert>
          )}
          {health.delivery?.failed && (
            <div className="flex w-full min-w-0 flex-col gap-1.5">
              <p className="text-sm text-muted-foreground">
                Last message failed · <TimeAgo iso={new Date(health.delivery.at).toISOString()} now={now} /> ·{" "}
                <Link to="/activity?problems=1" className="underline underline-offset-4">
                  See it in Activity
                </Link>
              </p>
              {health.diagnosis && <Diagnosis diagnosis={health.diagnosis} fixes={onEdit ? { focus: onEdit } : undefined} />}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
            <LastTest channel={c} now={now} sending={sending} fixes={onEdit ? { focus: onEdit } : undefined} />
            {onEdit && (
              <div className="ml-auto flex items-center gap-2">
                <Button size="sm" variant="outline" disabled={testBusy || !!c.problem} onClick={onTest}>
                  <Send />
                  {sending ? "Sending…" : "Send test"}
                </Button>
                <Button size="sm" variant="outline" onClick={() => onEdit()}>
                  Edit
                </Button>
              </div>
            )}
          </div>
        </>
      )}
    </CollapsibleRow>
  )
}

/** A Channel's last test. A failed one is a diagnosis, with `fixes` for someone who may edit the Channel. */
export function LastTest({
  channel: c,
  now,
  sending,
  fixes,
}: {
  channel: Channel
  now: number
  sending: boolean
  fixes?: DiagnosisFixes
}) {
  if (sending) return <p className="text-sm text-muted-foreground">Sending a test…</p>
  const t = c.lastTest
  if (!t) return <p className="text-sm text-muted-foreground">Not tested since Flowmon started.</p>
  if (!t.ok) {
    return (
      <div className="flex w-full min-w-0 flex-col gap-1.5">
        <p className="text-sm text-muted-foreground">
          Test failed · <TimeAgo iso={t.at} now={now} />
        </p>
        <Diagnosis diagnosis={t.diagnosis} fixes={fixes} />
      </div>
    )
  }
  return (
    <p className="flex min-w-0 items-start gap-2 text-sm">
      <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" />
      <span className="min-w-0 break-words">
        Test sent <span className="text-muted-foreground">· <TimeAgo iso={t.at} now={now} /></span>
      </span>
    </p>
  )
}

/**
 * Adds a Channel, or edits channel. The form is rendered from the kind's fields. A secret
 * you leave empty keeps its stored value; Clear removes it.
 */
export function ChannelSheet({
  api,
  kinds,
  channel,
  open,
  focus,
  onClose,
  onSaved,
  onAdded,
}: {
  api: ChannelApi
  kinds: ChannelKind[]
  channel?: Channel
  open: boolean
  /** The setting to put the focus on as it opens, for a fix. */
  focus?: FixSetting
  onClose: () => void
  /** After saving (with what was saved) or deleting. */
  onSaved: (saved?: Channel) => void
  /** After adding a Channel while more was typed: the sheet stays, and edits the Channel with this id. */
  onAdded: (id: string) => void
}) {
  const [kindName, setKindName] = useState(channel?.kind ?? kinds[0]?.kind ?? "")
  const kind = kinds.find((k) => k.kind === kindName)
  const focusKey = kind && focus && fixField(kind.fields, channel?.settings ?? {}, focus)
  return (
    <GuardedSheet thing="Channel" open={open} onClose={onClose}>
      <SheetContent
        className="data-[side=right]:w-full data-[side=right]:sm:max-w-md"
        onOpenAutoFocus={(e) => {
          if (!focusKey) return
          e.preventDefault()
          focusField(`channel-${channel?.id ?? "new"}-${focusKey}`)
        }}
      >
        <SheetHeader>
          <SheetTitle>{channel ? `Edit ${channel.name}` : "Add a Channel"}</SheetTitle>
          <SheetDescription>
            {channel ? `A ${channel.kindName} Channel.` : "Pick where messages should go."}
          </SheetDescription>
        </SheetHeader>
        {kind && (
          <ChannelForm
            // A new form for each kind, so one kind's values never leak into another's.
            key={kind.kind}
            api={api}
            kinds={kinds}
            kind={kind}
            channel={channel}
            onKind={setKindName}
            onClose={onClose}
            onSaved={onSaved}
            onAdded={onAdded}
          />
        )}
      </SheetContent>
    </GuardedSheet>
  )
}

function ChannelForm({
  api,
  kinds,
  kind,
  channel,
  onKind,
  onClose,
  onSaved,
  onAdded,
}: {
  api: ChannelApi
  kinds: ChannelKind[]
  kind: ChannelKind
  channel?: Channel
  onKind: (k: string) => void
  onClose: () => void
  /** After saving (with what was saved) or deleting. */
  onSaved: (saved?: Channel) => void
  /** After adding a Channel while more was typed: the sheet stays, and edits the Channel with this id. */
  onAdded: (id: string) => void
}) {
  const id = (k: string) => `channel-${channel?.id ?? "new"}-${k}`
  const form = useKindForm({ fields: kind.fields, stored: channel, defaultName: kind.name, thing: "Channel", id })
  // A Channel's secrets go apart from its settings: a typed one replaces what is stored, an empty
  // one removes it, and one left out is kept.
  const input = (): ChannelInput => {
    const settings: Record<string, string> = {}
    const secrets: Record<string, string> = {}
    for (const f of kind.fields) {
      const v = form.values[f.key]
      if (f.type !== "secret") settings[f.key] = v
      else if (form.cleared.includes(f.key)) secrets[f.key] = ""
      else if (v.trim()) secrets[f.key] = v
    }
    return { kind: kind.kind, name: form.name, enabled: form.enabled, settings, secrets }
  }
  const confirm = useConfirm()
  const root = useRef<HTMLFormElement>(null)
  const save = useSaveMutation({
    mutationFn: (sent: { input: ChannelInput; draft: KindDraft }) =>
      channel ? api.update(channel.id, sent.input) : api.create(sent.input),
    onSuccess: (saved, sent) => {
      onSaved(saved)
      // The sheet was closed meanwhile, and another may be open.
      if (!root.current) return
      const unsent = form.unsent(sent.draft, saved)
      if (!unsent) return onClose()
      form.keep(unsent)
      test.reset()
      if (!channel) onAdded(saved.id)
    },
  }, { success: (_sent, saved) => `${saved.name} ${channel ? "saved" : "added"}.`, failed: "Couldn't save the Channel" })
  const remove = useSaveMutation({
    mutationFn: () => api.remove(channel!.id),
    onSuccess: () => {
      onSaved()
      if (root.current) onClose()
    },
  }, { success: `${channel?.name} deleted.`, failed: "Couldn't delete the Channel" })
  const cancel = useDraft(form.draft)
  const test = useMutation({ mutationFn: () => api.testInput({ ...input(), id: channel?.id }) })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (form.validate()) save.mutate({ input: input(), draft: form.draft })
  }

  return (
    <form ref={root} onSubmit={submit} noValidate className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
        {!channel && (
          <Field id={id("kind")} label="Kind">
            <Select value={kind.kind} onValueChange={onKind}>
              <SelectTrigger id={id("kind")} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {kinds.map((k) => (
                  <SelectItem key={k.kind} value={k.kind}>
                    {k.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        )}
        <KindName form={form} maxLength={80} />
        <KindFields form={form} clearable />
        <KindEnabled form={form}>Send messages to it</KindEnabled>
        {test.data && (
          <TestOutcome
            answer={test.data}
            passed="Test sent. Check the other end."
            fixes={{
              focus: (setting) => {
                const key = fixField(kind.fields, form.values, setting)
                if (key) focusField(id(key))
              },
            }}
          />
        )}
        <FormError error={test.error ?? save.error ?? remove.error} />
      </div>
      <div className="border-t p-4">
        <FormActions>
          {channel && (
            <Button
              type="button"
              variant="ghost"
              className="mr-auto text-destructive"
              disabled={remove.isPending}
              onClick={async () => {
                const ok = await confirm({
                  title: `Delete ${channel.name}?`,
                  body: <p>Rules that send to it will have nowhere to go. Add it again to bring it back; Rules need picking it again.</p>,
                  confirmLabel: `Delete ${channel.name}`,
                  destructive: true,
                })
                if (ok) remove.mutate()
              }}
            >
              <Trash2 />
              Delete
            </Button>
          )}
          <Button type="button" variant="ghost" onClick={cancel}>
            Cancel
          </Button>
          <Button type="button" variant="outline" disabled={test.isPending} onClick={() => test.mutate()}>
            {test.isPending ? "Sending…" : "Send test"}
          </Button>
          <Button type="submit" disabled={save.isPending}>
            {channel ? "Save" : "Add"}
          </Button>
        </FormActions>
      </div>
    </form>
  )
}

/** A select's value for "no Channel". */
const NO_CHANNEL = "__none__"

/**
 * Chooses the SMTP Channel that users' email addresses are reached through. Without one,
 * a user who asks for email gets none, so it says so.
 */
function UserEmailChannel({ channels }: { channels: Channel[] }) {
  const queryClient = useQueryClient()
  const chosen = useQuery(userEmailChannelQuery())
  const save = useSaveMutation({
    mutationFn: (channel: string) => saveUserEmailChannel(channel),
    onSuccess: (r) => queryClient.setQueryData(userEmailChannelQuery().queryKey, r),
  }, {
    success: (c) => (c ? "Users' email goes through that Channel." : "Users get no email."),
    undo: async () => {
      const r = await saveUserEmailChannel(chosen.data?.channel ?? "")
      queryClient.setQueryData(userEmailChannelQuery().queryKey, r)
    },
    failed: "Couldn't save that",
    show: "user-email-channel",
  })
  const smtp = channels.filter((c) => c.kind === "email")
  if (smtp.length === 0 || chosen.isPending) return null
  const value = chosen.data?.channel ?? ""
  return (
    <div className="flex flex-col gap-2 rounded-lg border p-4">
      <label htmlFor="user-email-channel" className="text-sm font-medium">
        Send users' email through
      </label>
      <Select value={value || NO_CHANNEL} onValueChange={(v) => save.mutate(v === NO_CHANNEL ? "" : v)} disabled={save.isPending}>
        <SelectTrigger id="user-email-channel" size="sm" className="w-full sm:w-72">
          <SelectValue>{smtp.find((c) => c.id === value)?.name ?? "No Channel: users get no email"}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={NO_CHANNEL}>No Channel: users get no email</SelectItem>
          {smtp.map((c) => (
            <SelectItem key={c.id} value={c.id}>
              {c.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <p className="text-sm text-muted-foreground">
        A user who is a Recipient and asked for email on their profile gets messages at their own address through this Channel. Its own
        addresses are not used for them.
      </p>
      <FormError error={save.error ?? chosen.error} />
    </div>
  )
}
