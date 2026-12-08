import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ListChecks, MessageSquareText, Pencil, Plus, Trash2 } from "lucide-react"
import { useState } from "react"

import { MessageSheet } from "@/components/notification-message-editor"
import { ChannelPicker, CooldownSelect } from "@/components/notification-pickers"
import { RuleSheet } from "@/components/notification-rule-form"
import { EmptyState, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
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
import { cooldownLabel } from "@/lib/rule-fields"
import { cn } from "@/lib/utils"

const rulesKey = ["notification-rules"]

function RuleCard({
  rule,
  channels,
  users,
  me,
  setTold,
  save,
  saving,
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
  now: number
  onEdit: () => void
  onEditMessage: () => void
  onDelete: () => void
}) {
  const reachable = channels.filter((c) => rule.recipients.includes(c.id) && c.enabled)
  const reachableUsers = users.filter((u) => rule.recipients.includes(userRecipient(u.id)) && !userNote(u))
  const namesMe = !!me && rule.recipients.includes(userRecipient(me.id))
  return (
    <li className={cn("flex flex-col gap-4 rounded-xl border bg-card p-4 text-card-foreground", !rule.enabled && "opacity-80")}>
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
        <span className="min-w-0 basis-full text-muted-foreground sm:flex-1 sm:basis-0">
          {rule.cooldownSeconds === 0
            ? "Every Event is sent."
            : `After it tells you about something, it stays quiet about that thing for ${cooldownLabel(rule.cooldownSeconds)}.`}
          {rule.batches && " Several within 10 minutes go out as one message."}
        </span>
      </div>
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
 * its cooldown and when it last fired, and New Rule to make one from a Rule Template.
 * Wrapped in a WriteGate by the page, so a user who can't change Rules sees them with every
 * control disabled.
 */
export function RulesTab() {
  const queryClient = useQueryClient()
  const rules = useQuery({ queryKey: rulesKey, queryFn: ({ signal }) => fetchNotificationRules(signal) })
  const channels = useQuery({ queryKey: ["notification-channels"], queryFn: ({ signal }) => sharedChannels.list(signal) })
  const users = useQuery({ queryKey: ["notification-users"], queryFn: ({ signal }) => fetchNotificationUsers(signal) })
  const mine = useQuery({ queryKey: ["my-notifications"], queryFn: ({ signal }) => myNotifications.fetch(signal) })
  const setTold = useMutation({
    mutationFn: ({ rule, told }: { rule: string; told: boolean }) => {
      const muted = (mine.data?.mutedRules ?? []).filter((r) => r !== rule)
      return myNotifications.save({ mutedRules: told ? muted : [...muted, rule] })
    },
    onSuccess: (m) => queryClient.setQueryData(["my-notifications"], m),
  })
  const templates = useQuery({ queryKey: ["notification-templates"], queryFn: ({ signal }) => fetchRuleTemplates(signal), staleTime: Infinity })
  // "new", a Rule's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  // A Rule's id while its message is edited.
  const [editingMessage, setEditingMessage] = useState<string | null>(null)
  const refresh = () => void queryClient.invalidateQueries({ queryKey: rulesKey })
  const remove = useMutation({ mutationFn: (id: string) => deleteNotificationRule(id), onSuccess: refresh })
  const save = useMutation({
    mutationFn: ({ id, update }: { id: string; update: NotificationRuleUpdate }) => updateNotificationRule(id, update),
    onSuccess: (rule) => queryClient.setQueryData<NotificationRule[]>(rulesKey, (old) => old?.map((r) => (r.id === rule.id ? rule : r))),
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
      <div className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:items-center">
        <p className="max-w-prose text-sm text-muted-foreground">
          What Flowmon watches, and whom it tells. A Channel you add later isn't added to a Rule by itself: pick it here.
        </p>
        <Button size="sm" className="shrink-0" onClick={() => setEditing("new")}>
          <Plus />
          New Rule
        </Button>
      </div>
      {(save.isError || remove.isError || setTold.isError) && (
        <Alert variant="destructive">
          <AlertDescription>{(save.error ?? remove.error ?? setTold.error)?.message}</AlertDescription>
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
              setTold={(told) => setTold.mutate({ rule: r.id, told })}
              saving={save.isPending && save.variables?.id === r.id}
              save={(update) => save.mutate({ id: r.id, update })}
              now={rules.dataUpdatedAt}
              onEdit={() => setEditing(r.id)}
              onEditMessage={() => setEditingMessage(r.id)}
              onDelete={() => {
                if (confirm(`Delete this Rule?\n${r.sentence}\nIts earlier Events stay in Activity.`)) remove.mutate(r.id)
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
