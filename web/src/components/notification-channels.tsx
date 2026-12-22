import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Bell, CircleCheck, Send, Trash2 } from "lucide-react"
import { useState, type FormEvent } from "react"
import { Link } from "react-router"

import { AddButton } from "@/components/add-button"
import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { Diagnosis } from "@/components/diagnosis"
import { Status } from "@/components/status"
import { diagnosisOf, focusField, type DiagnosisFixes, type FixSetting } from "@/lib/diagnosis"
import { EmptyState, Field, FormActions, FormError, QueryError, SectionSkeleton, TimeAgo, Section, WriteGate } from "@/components/page"
import { GuardedSheet } from "@/components/guarded-sheet"
import { useDraft } from "@/hooks/use-draft"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { useSaveMutation } from "@/lib/query-client"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import {
  fetchChannelKinds,
  fetchNotificationRules,
  fetchReports,
  fetchSettings,
  fetchUserEmailChannel,
  saveUserEmailChannel,
  sharedChannels,
  type Channel,
  type ChannelApi,
  type ChannelField,
  type ChannelInput,
  type ChannelKind,
} from "@/lib/api"
import { channelHealth, latestDeliveries, recentEventsQuery } from "@/lib/attention"
import { inputOf, target } from "@/lib/channels"
import { statusWords } from "@/lib/status"

const channelsKey = ["notification-channels"]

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
  const channels = useQuery({ queryKey: channelsKey, queryFn: ({ signal }) => sharedChannels.list(signal) })
  const kinds = useQuery({ queryKey: ["notification-kinds"], queryFn: ({ signal }) => fetchChannelKinds(signal), staleTime: Infinity })
  const settings = useQuery({ queryKey: ["settings"], queryFn: ({ signal }) => fetchSettings(signal) })
  // Who uses each Channel, and its latest message, for the rows' summaries. Either may be refused or
  // fail; the rows then say less.
  const rules = useQuery({ queryKey: ["notification-rules"], queryFn: ({ signal }) => fetchNotificationRules(signal), enabled: full })
  const reports = useQuery({ queryKey: ["notification-reports"], queryFn: ({ signal }) => fetchReports(signal), enabled: full })
  const events = useQuery({ ...recentEventsQuery, enabled: full })
  // "new", a Channel's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  // The setting a fix opened the sheet at.
  const [focus, setFocus] = useState<FixSetting>()
  const edit = (id: string | null, at?: FixSetting) => {
    setEditing(id)
    setFocus(at)
  }
  const refresh = () => void queryClient.invalidateQueries({ queryKey: channelsKey })
  const toggle = useSaveMutation({
    mutationFn: (c: Channel) => sharedChannels.update(c.id, inputOf(c, !c.enabled)),
    onSuccess: refresh,
  }, {
    success: (c) => `${c.name} is ${c.enabled ? "off" : "on"}.`,
    undo: async (c) => {
      // Only "on" or "off" goes back; a rename or a new address since stays.
      const now = queryClient.getQueryData<Channel[]>(channelsKey)?.find((x) => x.id === c.id) ?? c
      await sharedChannels.update(c.id, inputOf(now, c.enabled))
      refresh()
    },
    failed: "Couldn't change the Channel",
    show: (c) => channelRowId(c.id),
  })
  const test = useMutation({ mutationFn: (c: Channel) => sharedChannels.test(c.id), onSettled: refresh })

  if (channels.isPending || kinds.isPending) return <SectionSkeleton rows={3} />
  if (channels.isError) return <QueryError title="Couldn't load the Channels" error={channels.error} />
  if (kinds.isError) return <QueryError title="Couldn't load the kinds of Channel" error={kinds.error} />
  const now = channels.dataUpdatedAt
  const editChannel = channels.data.find((c) => c.id === editing)
  const publicUrlMissing = settings.data && !settings.data.publicUrl.value
  const deliveries = latestDeliveries(events.data?.events ?? [])
  const usedBy = (id: string) => {
    if (!rules.data && !reports.data) return undefined
    const n = (rules.data ?? []).filter((r) => r.recipients.includes(id)).length
    const m = (reports.data ?? []).filter((r) => r.recipients.includes(id)).length
    const parts = [n > 0 && plural(n, "Rule"), m > 0 && plural(m, "Report")].filter(Boolean)
    return parts.length ? `used by ${parts.join(", ")}` : "used by nothing"
  }

  return (
    <div className="flex flex-col gap-4">
      <Section
        description="Where messages go."
        hintLabel="Channels"
        hint="Each Channel has its own Send test button, so you know it works before a Rule needs it."
        action={canChannels && <AddButton noun="Channel" onClick={() => setEditing("new")} />}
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
          action={canChannels && <AddButton noun="Channel" onClick={() => setEditing("new")} />}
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
        key={editing ?? "closed"}
        api={sharedChannels}
        kinds={kinds.data}
        channel={editChannel}
        open={editing !== null && (editing === "new" || !!editChannel)}
        focus={focus}
        onClose={() => edit(null)}
        onSaved={refresh}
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
              <AlertDescription>{c.problem}</AlertDescription>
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
        <Diagnosis diagnosis={diagnosisOf(t)!} fixes={fixes} />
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

/** The field of kind a fix focuses: where the Channel sends, or its first secret. */
function fixField(kind: ChannelKind, setting: FixSetting) {
  return setting === "credentials"
    ? kind.fields.find((f) => f.type === "secret")?.key
    : kind.fields.find((f) => f.endpoint && f.type !== "secret")?.key ?? kind.fields.find((f) => f.endpoint)?.key
}

/** A select's value for "none": Radix selects can't hold an empty string. */
const NONE = "__none__"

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
}: {
  api: ChannelApi
  kinds: ChannelKind[]
  channel?: Channel
  open: boolean
  /** The setting to put the focus on as it opens, for a fix. */
  focus?: FixSetting
  onClose: () => void
  onSaved: () => void
}) {
  const [kindName, setKindName] = useState(channel?.kind ?? kinds[0]?.kind ?? "")
  const kind = kinds.find((k) => k.kind === kindName)
  const focusKey = kind && focus && fixField(kind, focus)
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
}: {
  api: ChannelApi
  kinds: ChannelKind[]
  kind: ChannelKind
  channel?: Channel
  onKind: (k: string) => void
  onClose: () => void
  onSaved: () => void
}) {
  const [name, setName] = useState(channel?.name ?? kind.name)
  const [enabled, setEnabled] = useState(channel?.enabled ?? true)
  const [settings, setSettings] = useState<Record<string, string>>(() => {
    const out: Record<string, string> = {}
    for (const f of kind.fields) if (f.type !== "secret") out[f.key] = channel?.settings[f.key] ?? f.default ?? ""
    return out
  })
  // Secrets typed in this form, and stored ones it clears. Anything else is left out of the request.
  const [typed, setTyped] = useState<Record<string, string>>({})
  const [cleared, setCleared] = useState<string[]>([])
  const stored = (f: ChannelField) => !!channel?.secretsSet.includes(f.key)
  // A stored secret is kept only while the Channel connects to the same place.
  const endpointText = (f: ChannelField, v = "") => (f.type === "url" ? v.trim().replace(/\/+$/, "") : v.trim())
  const moved = kind.fields.some(
    (f) => f.endpoint && channel && endpointText(f, settings[f.key]) !== endpointText(f, channel.settings[f.key]),
  )

  const input = (): ChannelInput => {
    const secrets: Record<string, string> = {}
    for (const f of kind.fields) {
      if (f.type !== "secret") continue
      if (cleared.includes(f.key)) secrets[f.key] = ""
      else if (typed[f.key]?.trim()) secrets[f.key] = typed[f.key]
    }
    return { kind: kind.kind, name, enabled, settings, secrets }
  }
  const confirm = useConfirm()
  const save = useSaveMutation({
    mutationFn: () => (channel ? api.update(channel.id, input()) : api.create(input())),
    onSuccess: () => {
      onSaved()
      onClose()
    },
  }, { success: channel ? `${name.trim()} saved.` : `${name.trim()} added.`, failed: "Couldn't save the Channel" })
  const remove = useSaveMutation({
    mutationFn: () => api.remove(channel!.id),
    onSuccess: () => {
      onSaved()
      onClose()
    },
  }, { success: `${channel?.name} deleted.`, failed: "Couldn't delete the Channel" })
  const cancel = useDraft({ name, enabled, settings, typed, cleared })
  const id = (k: string) => `channel-${channel?.id ?? "new"}-${k}`
  const required = kind.fields.filter((f) => f.required && (f.type !== "secret" || !stored(f) || moved))
  const { errors, check, clear } = useFieldErrors<string>({
    name: id("name"),
    ...Object.fromEntries(required.map((f) => [f.key, id(f.key)])),
  })
  const test = useMutation({ mutationFn: () => api.testInput({ ...input(), id: channel?.id }) })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = {
      name: missing(name, "Give the Channel a name."),
      ...Object.fromEntries(
        required.map((f) => [f.key, missing((f.type === "secret" ? typed[f.key] : settings[f.key]) ?? "", `Fill in ${f.label}.`)]),
      ),
    }
    if (check(found)) save.mutate()
  }

  return (
    <form onSubmit={submit} noValidate className="flex min-h-0 flex-1 flex-col">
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
        <Field id={id("name")} label="Name" error={errors.name}>
          <Input
            id={id("name")}
            value={name}
            onChange={(e) => {
              setName(e.target.value)
              clear("name")
            }}
            maxLength={80}
            {...invalid(id("name"), errors.name)}
          />
        </Field>
        {kind.fields.map((f) => {
          if (f.type === "select") {
            return (
              <Field key={f.key} id={id(f.key)} label={f.label} hint={f.help}>
                <Select
                  value={settings[f.key] || NONE}
                  onValueChange={(v) => setSettings({ ...settings, [f.key]: v === NONE ? "" : v })}
                >
                  <SelectTrigger id={id(f.key)} className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(f.options ?? []).map((o) => (
                      <SelectItem key={o.value || NONE} value={o.value || NONE}>
                        {o.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
            )
          }
          if (f.type === "secret") {
            const isCleared = cleared.includes(f.key)
            const placeholder = isCleared
              ? "Will be removed when you save"
              : stored(f)
                ? moved
                  ? "Enter again for the changed connection"
                  : "Set. Leave empty to keep it."
                : (f.placeholder ?? "")
            const props = {
              id: id(f.key),
              value: typed[f.key] ?? "",
              placeholder,
              autoComplete: "off",
              disabled: isCleared,
              ...invalid(id(f.key), errors[f.key]),
              onChange: (e: { target: { value: string } }) => {
                clear(f.key)
                setTyped({ ...typed, [f.key]: e.target.value })
              },
            }
            return (
              <Field
                key={f.key}
                id={id(f.key)}
                label={f.label}
                error={errors[f.key]}
                hint={
                  <>
                    {f.help}
                    {stored(f) && (
                      <>
                        {f.help && " "}
                        <button
                          type="button"
                          className="underline underline-offset-4"
                          onClick={() =>
                            setCleared(isCleared ? cleared.filter((k) => k !== f.key) : [...cleared, f.key])
                          }
                        >
                          {isCleared ? "Keep it" : "Remove it"}
                        </button>
                      </>
                    )}
                  </>
                }
              >
                {f.multiline ? (
                  <Textarea {...props} rows={3} className="font-mono" spellCheck={false} />
                ) : (
                  <Input {...props} type="password" />
                )}
              </Field>
            )
          }
          const common = {
            id: id(f.key),
            autoComplete: "off",
            placeholder: f.placeholder,
            value: settings[f.key] ?? "",
            ...invalid(id(f.key), errors[f.key]),
          }
          return (
            <Field key={f.key} id={id(f.key)} label={f.label} hint={f.help} error={errors[f.key]}>
              {f.type === "list" ? (
                <Textarea
                  {...common}
                  rows={2}
                  spellCheck={false}
                  onChange={(e) => {
                    setSettings({ ...settings, [f.key]: e.target.value })
                    clear(f.key)
                  }}
                />
              ) : (
                <Input
                  {...common}
                  type={f.type === "url" ? "url" : "text"}
                  inputMode={f.type === "number" ? "numeric" : undefined}
                  pattern={f.type === "number" ? "[0-9]*" : undefined}
                  className={f.type === "url" ? "font-mono" : undefined}
                  onChange={(e) => {
                    setSettings({ ...settings, [f.key]: e.target.value })
                    clear(f.key)
                  }}
                />
              )}
            </Field>
          )
        })}
        <label htmlFor={id("enabled")} className="flex items-center gap-3 text-sm">
          <Switch id={id("enabled")} checked={enabled} onCheckedChange={setEnabled} />
          Send messages to it
        </label>
        {test.data?.ok && (
          <p className="flex items-start gap-2 text-sm">
            <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" />
            <span className="min-w-0 break-words">Test sent. Check the other end.</span>
          </p>
        )}
        {test.data && !test.data.ok && (
          <Diagnosis
            diagnosis={diagnosisOf(test.data)!}
            fixes={{
              focus: (setting) => {
                const key = fixField(kind, setting)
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
  const chosen = useQuery({ queryKey: ["user-email-channel"], queryFn: ({ signal }) => fetchUserEmailChannel(signal) })
  const save = useSaveMutation({
    mutationFn: (channel: string) => saveUserEmailChannel(channel),
    onSuccess: (r) => queryClient.setQueryData(["user-email-channel"], r),
  }, {
    success: (c) => (c ? "Users' email goes through that Channel." : "Users get no email."),
    undo: async () => {
      const r = await saveUserEmailChannel(chosen.data?.channel ?? "")
      queryClient.setQueryData(["user-email-channel"], r)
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
