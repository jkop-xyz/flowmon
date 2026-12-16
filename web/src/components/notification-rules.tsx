import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ListChecks, MessageSquareText, Pencil, Trash2 } from "lucide-react"
import { useState } from "react"

import { AddButton } from "@/components/add-button"
import { MessageSheet } from "@/components/notification-message-editor"
import { ChannelPicker, CooldownSelect } from "@/components/notification-pickers"
import { RuleSheet } from "@/components/notification-rule-form"
import { EmptyState, QueryError, SectionSkeleton, TimeAgo, Section } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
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
import { saved } from "@/lib/query-client"
import { cn } from "@/lib/utils"

const rulesKey = ["notification-rules"]

/** The element an error toast's Show goes to. */
const ruleCardId = (id: string) => `rule-card-${id}`

/** What a change to a Rule says when it saved: the setting that changed, in the Rule's name. */
function ruleSaved(name: string, update: NotificationRuleUpdate) {
  if (update.enabled !== undefined) return `${name} is ${update.enabled ? "on" : "off"}.`
  if (update.recipients) return `Who ${name} tells is saved.`
  if (update.cooldownSeconds !== undefined) return `Cooldown for ${name} is saved.`
  return `${name} is saved.`
}

/** What `update` changes, as it is now: the update that puts it back. */
function before(rule: NotificationRule, update: NotificationRuleUpdate): NotificationRuleUpdate {
  return Object.fromEntries(Object.keys(update).map((k) => [k, rule[k as keyof NotificationRule]]))
}

export function RuleCard({
  rule,
  channels,
  users,
  me,
  setTold,
  save,
  saving,
  error,
  now,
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
  /** Why the last change to this Rule didn't save. It shows on the card, where the control that failed is. */
  error?: string
  now: number
  onEdit: () => void
  onEditMessage: () => void
  onDelete: () => void
}) {
  const reachable = channels.filter((c) => rule.recipients.includes(c.id) && c.enabled)
  const reachableUsers = users.filter((u) => rule.recipients.includes(userRecipient(u.id)) && !userNote(u))
  const namesMe = !!me && rule.recipients.includes(userRecipient(me.id))
  return (
    <li id={ruleCardId(rule.id)} className={cn("flex flex-col gap-4 rounded-lg border p-4", !rule.enabled && "opacity-80", error && "border-destructive/50")}>
      <div className="flex items-start gap-3">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{rule.name}</span>
            {rule.builtin && <Badge variant="secondary">Built in</Badge>}
            {!rule.enabled && <Badge variant="outline">Off</Badge>}
          </div>
          <p className="text-sm text-muted-foreground">{rule.sentence}</p>
          <p className="text-xs text-muted-foreground">
            {rule.lastFired ? (
              <>
                Last fired <TimeAgo iso={rule.lastFired} now={now} />
              </>
            ) : (
              "Never fired"
            )}
          </p>
        </div>
        <label className="flex shrink-0 items-center gap-2 text-sm">
          <Switch checked={rule.enabled} disabled={saving} onCheckedChange={(enabled) => save({ enabled })} aria-label={`${rule.name} is on`} />
          <span className="sr-only sm:not-sr-only">{rule.enabled ? "On" : "Off"}</span>
        </label>
      </div>
      <ChannelPicker id={rule.id} channels={channels} chosen={rule.recipients} onChange={(recipients) => save({ recipients })} />
      {rule.enabled && (channels.length > 0 || users.length > 0) && reachable.length + reachableUsers.length === 0 && (
        <Alert variant="warning">
          <AlertDescription>
            {rule.recipients.length === 0 ? "Nobody is told yet. Pick a Channel or a user above." : "Every Channel picked is off, and no user picked can be reached."}{" "}
            Events are still recorded in Activity.
          </AlertDescription>
        </Alert>
      )}
      {namesMe && me && (
        <label className="flex items-center gap-3 text-sm">
          <Switch
            checked={!me.mutedRules.includes(rule.id)}
            onCheckedChange={setTold}
            aria-label={`Tell me about ${rule.name}`}
          />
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
        <Alert variant="destructive">
          <AlertDescription>Didn't save: {error}. It is back as it was.</AlertDescription>
        </Alert>
      )}
      {rule.problem && (
        <Alert variant="warning">
          <AlertDescription>{rule.problem}</AlertDescription>
        </Alert>
      )}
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
    </li>
  )
}

/**
 * The Rules tab: the Rules as sentences, each with an on/off switch, the Channels it tells,
 * its cooldown and when it last fired, and Add Rule to make one from a Rule Template.
 * Wrapped in a WriteGate by the page, so a user who can't change Rules sees them with every
 * control disabled.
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
  type Told = { rule: string; told: boolean; name: string; before: string[] }
  const setTold = useMutation({
    mutationFn: ({ rule, told, before }: Told) => {
      const muted = before.filter((r) => r !== rule)
      return setMine(told ? muted : [...muted, rule])
    },
    meta: saved<Told>({
      success: (v) => (v.told ? `You'll be told about ${v.name}.` : `You won't be told about ${v.name}. The others still are.`),
      undo: (v) => setMine(v.before),
      failed: "Couldn't change that",
    }),
  })
  const templates = useQuery({ queryKey: ["notification-templates"], queryFn: ({ signal }) => fetchRuleTemplates(signal), staleTime: Infinity })
  // "new", a Rule's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  // A Rule's id while its message is edited.
  const [editingMessage, setEditingMessage] = useState<string | null>(null)
  const refresh = () => void queryClient.invalidateQueries({ queryKey: rulesKey })
  const confirm = useConfirm()
  const remove = useMutation({
    mutationFn: (rule: NotificationRule) => deleteNotificationRule(rule.id),
    onSuccess: refresh,
    meta: saved<NotificationRule>({ success: "Rule deleted.", failed: "Couldn't delete the Rule" }),
  })
  const put = async (id: string, update: NotificationRuleUpdate) => {
    const rule = await updateNotificationRule(id, update)
    queryClient.setQueryData<NotificationRule[]>(rulesKey, (old) => old?.map((r) => (r.id === rule.id ? rule : r)))
    return rule
  }
  type Change = { id: string; name: string; update: NotificationRuleUpdate; before: NotificationRuleUpdate }
  const save = useMutation({
    mutationFn: (c: Change) => put(c.id, c.update),
    meta: saved<Change>({
      success: (c) => ruleSaved(c.name, c.update),
      undo: (c) => put(c.id, c.before),
      failed: "Couldn't save the Rule",
      show: (c) => ruleCardId(c.id),
    }),
  })

  if (rules.isPending || channels.isPending || users.isPending || templates.isPending) return <SectionSkeleton rows={3} />
  if (rules.isError) return <QueryError title="Couldn't load the Rules" error={rules.error} />
  if (channels.isError) return <QueryError title="Couldn't load the Channels" error={channels.error} />
  if (users.isError) return <QueryError title="Couldn't load the users" error={users.error} />
  if (templates.isError) return <QueryError title="Couldn't load the Rule Templates" error={templates.error} />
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
        action={<AddButton noun="Rule" onClick={() => setEditing("new")} />}
      />
      {(remove.isError || setTold.isError) && (
        <Alert variant="destructive">
          <AlertDescription>{(remove.error ?? setTold.error)?.message}</AlertDescription>
        </Alert>
      )}
      {rules.data.length === 0 ? (
        <EmptyState icon={ListChecks} title="No Rules">
          <p>The built-in Rules are created when Flowmon starts.</p>
        </EmptyState>
      ) : (
        <ul className="flex flex-col gap-3">
          {rules.data.map((r) => (
            <RuleCard
              key={r.id}
              rule={r}
              channels={channels.data}
              users={users.data}
              me={mine.data}
              setTold={(told) => setTold.mutate({ rule: r.id, told, name: r.name, before: mine.data?.mutedRules ?? [] })}
              saving={save.isPending && save.variables?.id === r.id}
              error={save.isError && save.variables?.id === r.id ? save.error.message : undefined}
              save={(update) => save.mutate({ id: r.id, name: r.name, update, before: before(r, update) })}
              now={rules.dataUpdatedAt}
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
        </ul>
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
        onSaved={refresh}
      />
    </div>
  )
}
