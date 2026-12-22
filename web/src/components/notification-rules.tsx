import { useQuery, useQueryClient } from "@tanstack/react-query"
import { ListChecks, MessageSquareText, Pencil, Trash2 } from "lucide-react"
import { useEffect, useState } from "react"
import { Link } from "react-router"

import { AddButton } from "@/components/add-button"
import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { LearningPeriodRow } from "@/components/collection-settings"
import { MessageSheet } from "@/components/notification-message-editor"
import { ChannelPicker, CooldownSelect, UnreachableUsers } from "@/components/notification-pickers"
import { RuleSheet } from "@/components/notification-rule-form"
import { EmptyState, QueryError, SectionSkeleton, TimeAgo, Section, WriteGate } from "@/components/page"
import { Status } from "@/components/status"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import {
  deleteNotificationRule,
  fetchNotificationUsers,
  fetchNotificationRules,
  fetchRuleTemplates,
  myNotifications,
  sharedChannels,
  updateNotificationRule,
  userRecipient,
  type Channel,
  type NotificationRule,
  type NotificationRuleUpdate,
  type NotificationUser,
  type UserNotifications,
} from "@/lib/api"
import { userNote } from "@/lib/channels"
import { useSaveMutation } from "@/lib/query-client"
import { statusWords, type Tone } from "@/lib/status"

const rulesKey = ["notification-rules"]

/**
 * One change to a Rule, as the one thing that changed: Undo and the save itself apply it to the
 * Rule as it is then, so they never carry back what someone changed since.
 */
type RuleEdit =
  | { field: "enabled"; to: boolean; was: boolean }
  | { field: "cooldownSeconds"; to: number; was: number }
  | { field: "recipients"; add: string[]; remove: string[] }

/** The edit that `update` makes to `rule`, as shown now. */
function editOf(rule: NotificationRule, update: NotificationRuleUpdate): RuleEdit | undefined {
  if (update.enabled !== undefined) return { field: "enabled", to: update.enabled, was: rule.enabled }
  if (update.cooldownSeconds !== undefined) return { field: "cooldownSeconds", to: update.cooldownSeconds, was: rule.cooldownSeconds }
  if (update.recipients) {
    const next = new Set(update.recipients)
    const had = new Set(rule.recipients)
    return {
      field: "recipients",
      add: update.recipients.filter((r) => !had.has(r)),
      remove: rule.recipients.filter((r) => !next.has(r)),
    }
  }
}

function reverse(e: RuleEdit): RuleEdit {
  if (e.field === "recipients") return { field: "recipients", add: e.remove, remove: e.add }
  return { ...e, to: e.was, was: e.to } as RuleEdit
}

/** The update that makes `e` to `rule` as it is now. Recipients keep their order. */
function updateOf(rule: NotificationRule, e: RuleEdit): NotificationRuleUpdate {
  if (e.field === "enabled") return { enabled: e.to }
  if (e.field === "cooldownSeconds") return { cooldownSeconds: e.to }
  const gone = new Set(e.remove)
  return { recipients: [...rule.recipients.filter((r) => !gone.has(r)), ...e.add.filter((r) => !rule.recipients.includes(r))] }
}

/** What a change to a Rule says when it saved: the setting that changed, in the Rule's name. */
function ruleSaved(name: string, e: RuleEdit) {
  if (e.field === "enabled") return `${name} is ${e.to ? "on" : "off"}.`
  if (e.field === "recipients") return `Who ${name} tells is saved.`
  return `Cooldown for ${name} is saved.`
}

/** The anchor of a Rule's row: a link or a toast's Show to it opens the row. */
const ruleRowId = (id: string) => `rule-${id}`

/** Who a Rule tells, in a few words: "Ops, maria +2". */
function toldNames(rule: NotificationRule, channels: Channel[], users: NotificationUser[]) {
  const names = rule.recipients.flatMap((r) => {
    const c = channels.find((c) => c.id === r)
    if (c) return [c.name]
    const u = users.find((u) => userRecipient(u.id) === r)
    return u ? [u.username] : []
  })
  if (names.length === 0) return "Nobody"
  return names.length > 2 ? `${names.slice(0, 2).join(", ")} +${names.length - 2}` : names.join(", ")
}

/**
 * How a Rule is doing, as its row shows it. A Rule that is on but reaches nobody, whose last
 * message failed, or that can't measure anything needs a look, and its row opens by itself.
 */
function ruleState(rule: NotificationRule, channels: Channel[], users: NotificationUser[]) {
  const reachable = channels.filter((c) => rule.recipients.includes(c.id) && c.enabled)
  const reachableUsers = users.filter((u) => rule.recipients.includes(userRecipient(u.id)) && !userNote(u))
  // With no Channel or user at all, every Rule reaches nobody; the picker says so instead.
  const nobody = (channels.length > 0 || users.length > 0) && reachable.length + reachableUsers.length === 0
  const state: { tone: Tone; word?: string } = !rule.enabled
    ? { tone: "idle", word: statusWords.off.word }
    : rule.lastSendFailed
      ? { tone: "failing", word: "Last send failed" }
      : nobody
        ? { tone: "warning", word: "Tells nobody" }
        : rule.problem
          ? { tone: "warning", word: "Can't measure" }
          : { tone: "ok" }
  return { ...state, nobody: rule.enabled && nobody, attention: state.tone === "failing" || state.tone === "warning" }
}

function RuleRow({
  rule,
  channels,
  users,
  me,
  setTold,
  save,
  saving,
  error,
  now,
  arrived,
  onEdit,
  onEditMessage,
  onDelete,
}: {
  rule: NotificationRule
  channels: Channel[]
  users: NotificationUser[]
  /** The signed-in user's own notification settings, once loaded. */
  me?: UserNotifications
  /** Turns the Rule on or off for the signed-in user only. */
  setTold: (told: boolean) => void
  save: (u: NotificationRuleUpdate) => void
  saving: boolean
  /** Why the last change to this Rule didn't save. It shows in the row, which opens, where the control that failed is. */
  error?: string
  now: number
  /** The Rule was just added: its row opens and is marked for a moment. */
  arrived?: boolean
  onEdit: () => void
  onEditMessage: () => void
  onDelete: () => void
}) {
  const canWrite = useCan("rules:write")
  const state = ruleState(rule, channels, users)
  const told = toldNames(rule, channels, users)
  const namesMe = !!me && rule.recipients.includes(userRecipient(me.id))
  const fired = rule.lastFired ? (
    <>
      fired <TimeAgo iso={rule.lastFired} now={now} />
    </>
  ) : (
    "never fired"
  )
  return (
    <CollapsibleRow
      id={ruleRowId(rule.id)}
      title={
        // The condition tells two Rules of one kind apart; the kind follows, quieter.
        <span title={`${rule.sentence} · ${rule.name}`}>
          {rule.sentence} <span className="font-normal text-muted-foreground">{rule.name}</span>
        </span>
      }
      summary={<Status tone={state.tone} label={state.word ?? told} detail={rule.enabled ? fired : told} />}
      action={
        canWrite && (
          <Switch checked={rule.enabled} disabled={saving} onCheckedChange={(enabled) => save({ enabled })} aria-label={`${rule.name} is on`} />
        )
      }
      attention={state.attention || !!error}
      targeted={arrived}
      highlight={arrived}
    >
      <WriteGate permission="rules:write">
        <ChannelPicker
          id={rule.id}
          channels={channels}
          chosen={rule.recipients}
          onChange={(recipients) => save({ recipients })}
          noteUnreachable={false}
        />
        {state.nobody && (
          <Alert variant="warning">
            <AlertDescription>
              {rule.recipients.length === 0 ? "Nobody is told yet. Pick a Channel or a user above." : "Every Channel picked is off, and no user picked can be reached."}{" "}
              Events are still recorded in Activity.
            </AlertDescription>
          </Alert>
        )}
        {rule.enabled && rule.lastSendFailed && (
          <Alert variant="destructive" role="note">
            <AlertDescription>
              Its last message didn't reach everyone.{" "}
              <Link to="/activity?problems=1" className="underline underline-offset-4">
                See the problems in Activity
              </Link>
            </AlertDescription>
          </Alert>
        )}
        {namesMe && me && (
          <label className="flex items-center gap-3 text-sm">
            <Switch checked={!me.mutedRules.includes(rule.id)} onCheckedChange={setTold} aria-label={`Tell me about ${rule.name}`} />
            <span>
              Tell me about this
              <span className="text-muted-foreground"> · only you; the others still get it</span>
            </span>
          </label>
        )}
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
          <span className="font-medium" id={`${rule.id}-cooldown`}>
            Cooldown
          </span>
          <CooldownSelect id={`${rule.id}-cooldown`} value={rule.cooldownSeconds} onChange={(cooldownSeconds) => save({ cooldownSeconds })} disabled={saving} />
          {rule.batches && <span className="text-muted-foreground">· batches within 10 min</span>}
        </div>
        {error && (
          <Alert variant="destructive" role="note">
            <AlertDescription>Didn't save: {error}. It is back as it was.</AlertDescription>
          </Alert>
        )}
        {rule.problem && (
          <Alert variant="warning">
            <AlertDescription>{rule.problem}</AlertDescription>
          </Alert>
        )}
        {canWrite && (
          <div className="flex flex-wrap justify-end gap-2">
            <Button size="sm" variant="outline" onClick={onEditMessage}>
              <MessageSquareText />
              Message
              {rule.kinds.some((k) => k.override.title || k.override.body) && <Badge variant="secondary">Edited</Badge>}
            </Button>
            {(!rule.builtin || rule.params.length > 0) && (
              <Button size="sm" variant="outline" onClick={onEdit}>
                <Pencil />
                Edit
              </Button>
            )}
            {!rule.builtin && (
              <Button size="sm" variant="ghost" className="text-destructive" aria-label={`Delete: ${rule.sentence}`} onClick={onDelete}>
                <Trash2 />
                Delete
              </Button>
            )}
          </div>
        )}
      </WriteGate>
    </CollapsibleRow>
  )
}

/**
 * The Rules tab: the Learning period, then one row per Rule with its on/off switch, whom it
 * tells and when it last fired; opening a Rule shows the rest. Add Rule makes one from a Rule
 * Template, and the new Rule's row opens and comes into view. A user who can't change Rules
 * sees them with every control disabled and no switches or buttons.
 */
export function RulesTab() {
  const queryClient = useQueryClient()
  const rules = useQuery({ queryKey: rulesKey, queryFn: ({ signal }) => fetchNotificationRules(signal) })
  const channels = useQuery({ queryKey: ["notification-channels"], queryFn: ({ signal }) => sharedChannels.list(signal) })
  const users = useQuery({ queryKey: ["notification-users"], queryFn: ({ signal }) => fetchNotificationUsers(signal) })
  const mine = useQuery({ queryKey: ["my-notifications"], queryFn: ({ signal }) => myNotifications.fetch(signal) })
  const setMine = async (mutedRules: string[]) => {
    const m = await myNotifications.save({ mutedRules })
    queryClient.setQueryData(["my-notifications"], m)
    return m
  }
  // Both saves wait for the one before, and read the cache when they run: two quick clicks both land.
  const mineNow = () => queryClient.getQueryData<UserNotifications>(["my-notifications"])?.mutedRules ?? []
  const withTold = (rule: string, told: boolean) => {
    const muted = mineNow().filter((r) => r !== rule)
    return setMine(told ? muted : [...muted, rule])
  }
  type Told = { rule: string; told: boolean; name: string }
  const setTold = useSaveMutation({
    mutationFn: ({ rule, told }: Told) => withTold(rule, told),
    scope: { id: "my-notifications" },
  }, {
    success: (v) => (v.told ? `You'll be told about ${v.name}.` : `You won't be told about ${v.name}. The others still are.`),
    undo: (v) => withTold(v.rule, !v.told),
    failed: "Couldn't change that",
  })
  const templates = useQuery({ queryKey: ["notification-templates"], queryFn: ({ signal }) => fetchRuleTemplates(signal), staleTime: Infinity })
  // "new", a Rule's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  // A Rule's id while its message is edited.
  const [editingMessage, setEditingMessage] = useState<string | null>(null)
  const refresh = () => void queryClient.invalidateQueries({ queryKey: rulesKey })
  // The Rule just added: its row opens, comes into view with focus on it, and is marked for a moment.
  const [arrived, setArrived] = useState<string | null>(null)
  const added = (rule: NotificationRule) => {
    queryClient.setQueryData<NotificationRule[]>(rulesKey, (old) => (old?.some((r) => r.id === rule.id) ? old : [...(old ?? []), rule]))
    setArrived(rule.id)
    refresh()
  }
  useEffect(() => {
    if (!arrived) return
    // Held here: the timers can outlive the page they were set on (a test's teardown removes the global).
    const doc = document
    // A frame later, so the closing sheet has let go of focus and finds it moved on purpose.
    const frame = requestAnimationFrame(() => {
      const row = doc.getElementById(ruleRowId(arrived))
      row?.querySelector<HTMLElement>('[data-slot="collapsible-trigger"]')?.focus({ preventScroll: true })
      row?.scrollIntoView?.({ block: "start", behavior: "smooth" })
    })
    const timer = setTimeout(() => setArrived(null), 2500)
    return () => {
      cancelAnimationFrame(frame)
      clearTimeout(timer)
    }
  }, [arrived])
  const canWrite = useCan("rules:write")
  const confirm = useConfirm()
  const remove = useSaveMutation({
    mutationFn: (rule: NotificationRule) => deleteNotificationRule(rule.id),
    onSuccess: refresh,
  }, { success: "Rule deleted.", failed: "Couldn't delete the Rule" })
  const put = async (id: string, update: NotificationRuleUpdate) => {
    const rule = await updateNotificationRule(id, update)
    queryClient.setQueryData<NotificationRule[]>(rulesKey, (old) => old?.map((r) => (r.id === rule.id ? rule : r)))
    return rule
  }
  const apply = async (id: string, e: RuleEdit) => {
    const now = queryClient.getQueryData<NotificationRule[]>(rulesKey)?.find((r) => r.id === id)
    if (!now) throw new Error("the Rule is gone")
    return put(id, updateOf(now, e))
  }
  type Change = { id: string; name: string; edit: RuleEdit }
  // Saves wait for the one before and read the Rule as it is then, so two quick clicks both land.
  const save = useSaveMutation({
    mutationFn: (c: Change) => apply(c.id, c.edit),
    scope: { id: "notification-rules" },
  }, {
    success: (c) => ruleSaved(c.name, c.edit),
    undo: (c) => apply(c.id, reverse(c.edit)),
    failed: "Couldn't save the Rule",
    show: (c) => ruleRowId(c.id),
  })

  if (rules.isPending || channels.isPending || users.isPending || templates.isPending) return <SectionSkeleton rows={3} />
  if (rules.isError) return <QueryError title="Couldn't load the Rules" error={rules.error} />
  if (channels.isError) return <QueryError title="Couldn't load the Channels" error={channels.error} />
  if (users.isError) return <QueryError title="Couldn't load the users" error={users.error} />
  if (templates.isError) return <QueryError title="Couldn't load the Rule Templates" error={templates.error} />
  // Said once here, not in each Rule that tells them.
  const unreachable = users.data.filter((u) => userNote(u) && rules.data.some((r) => r.recipients.includes(userRecipient(u.id))))
  const editRule = rules.data.find((r) => r.id === editing)
  const messageRule = rules.data.find((r) => r.id === editingMessage)
  return (
    <div className="flex flex-col gap-4">
      <Section
        description="What Flowmon watches, and whom it tells."
        hintLabel="Rules"
        hint={
          <>
            <p>A Channel you add later isn't added to a Rule by itself: pick it here.</p>
            <p>
              Cooldown: after a Rule tells you about something, it stays quiet about that thing for this long. 0 sends
              every Event. Several Events within 10 minutes go out as one message for Rules that batch.
            </p>
          </>
        }
        action={canWrite && <AddButton noun="Rule" onClick={() => setEditing("new")} />}
      />
      {unreachable.length > 0 && (
        <Alert role="note">
          <AlertDescription>
            <UnreachableUsers users={unreachable} what="the Rules that tell them" />
          </AlertDescription>
        </Alert>
      )}
      {(remove.isError || setTold.isError) && (
        <Alert variant="destructive" role="note">
          <AlertDescription>{(remove.error ?? setTold.error)?.message}</AlertDescription>
        </Alert>
      )}
      <RowList>
        <LearningPeriodRow />
        {rules.data.map((r) => (
          <RuleRow
            key={r.id}
            rule={r}
            channels={channels.data}
            users={users.data}
            me={mine.data}
            setTold={(told) => setTold.mutate({ rule: r.id, told, name: r.name })}
            saving={save.isPending && save.variables?.id === r.id}
            error={save.isError && save.variables?.id === r.id ? save.error.message : undefined}
            save={(update) => {
              const edit = editOf(r, update)
              if (edit) save.mutate({ id: r.id, name: r.name, edit })
            }}
            now={rules.dataUpdatedAt}
            arrived={arrived === r.id}
            onEdit={() => setEditing(r.id)}
            onEditMessage={() => setEditingMessage(r.id)}
            onDelete={async () => {
              const ok = await confirm({
                title: `Delete ${r.name}?`,
                body: (
                  <>
                    <p>{r.sentence}</p>
                    <p>It stops telling anyone. Its earlier Events stay in Activity.</p>
                  </>
                ),
                confirmLabel: "Delete Rule",
                destructive: true,
              })
              if (ok) remove.mutate(r)
            }}
          />
        ))}
      </RowList>
      {rules.data.length === 0 && (
        <EmptyState icon={ListChecks} title="No Rules">
          <p>The built-in Rules are created when Flowmon starts.</p>
        </EmptyState>
      )}
      {messageRule && (
        <MessageSheet key={messageRule.id} rule={messageRule} open onClose={() => setEditingMessage(null)} onSaved={refresh} />
      )}
      <RuleSheet
        key={editing ?? "closed"}
        templates={templates.data}
        channels={channels.data}
        rule={editRule}
        open={editing !== null && (editing === "new" || !!editRule)}
        onClose={() => setEditing(null)}
        onSaved={(saved) => (editing === "new" ? added(saved) : refresh())}
      />
    </div>
  )
}
