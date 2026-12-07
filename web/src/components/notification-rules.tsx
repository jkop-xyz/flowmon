import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ListChecks } from "lucide-react"
import { Link } from "react-router"

import { EmptyState, QueryError, SectionSkeleton } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import {
  fetchChannels,
  fetchNotificationRules,
  updateNotificationRule,
  type Channel,
  type NotificationRule,
  type NotificationRuleUpdate,
} from "@/lib/api"
import { cn } from "@/lib/utils"

const rulesKey = ["notification-rules"]

const cooldowns = [
  { seconds: 0, label: "No cooldown" },
  { seconds: 600, label: "10 minutes" },
  { seconds: 3600, label: "1 hour" },
  { seconds: 6 * 3600, label: "6 hours" },
  { seconds: 24 * 3600, label: "1 day" },
]

function cooldownLabel(seconds: number) {
  return cooldowns.find((c) => c.seconds === seconds)?.label ?? `${Math.round(seconds / 60)} minutes`
}

/** Picks the Channels a Rule sends to: one toggle each, and a shortcut for all of them. */
function Recipients({
  rule,
  channels,
  save,
}: {
  rule: NotificationRule
  channels: Channel[]
  save: (u: NotificationRuleUpdate) => void
}) {
  const chosen = new Set(rule.recipients)
  const toggle = (id: string) => save({ recipients: channels.map((c) => c.id).filter((c) => (c === id ? !chosen.has(id) : chosen.has(c))) })
  const all = channels.length > 0 && channels.every((c) => chosen.has(c.id))
  return (
    <div className="flex flex-col gap-2">
      <span className="text-sm font-medium" id={`${rule.id}-recipients`}>
        Tell
      </span>
      {channels.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          No Channels yet.{" "}
          <Link to="/notifications/channels" className="underline underline-offset-4">
            Add one
          </Link>{" "}
          to get messages.
        </p>
      ) : (
        <div role="group" aria-labelledby={`${rule.id}-recipients`} className="flex flex-wrap items-center gap-2">
          {channels.map((c) => (
            <button
              key={c.id}
              type="button"
              aria-pressed={chosen.has(c.id)}
              onClick={() => toggle(c.id)}
              className={cn(
                "inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-sm transition-colors disabled:cursor-not-allowed disabled:opacity-60",
                chosen.has(c.id) ? "border-area bg-area/10 font-medium text-foreground" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {c.name}
              {!c.enabled && <span className="text-xs text-muted-foreground">(off)</span>}
            </button>
          ))}
          <Button size="sm" variant="ghost" disabled={all} onClick={() => save({ recipients: channels.map((c) => c.id) })}>
            All Channels
          </Button>
        </div>
      )}
    </div>
  )
}

function RuleCard({ rule, channels, save, saving }: { rule: NotificationRule; channels: Channel[]; save: (u: NotificationRuleUpdate) => void; saving: boolean }) {
  const reachable = channels.filter((c) => rule.recipients.includes(c.id) && c.enabled)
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
        </div>
        <label className="flex shrink-0 items-center gap-2 text-sm">
          <Switch checked={rule.enabled} disabled={saving} onCheckedChange={(enabled) => save({ enabled })} aria-label={`${rule.name} is on`} />
          <span className="sr-only sm:not-sr-only">{rule.enabled ? "On" : "Off"}</span>
        </label>
      </div>
      <Recipients rule={rule} channels={channels} save={save} />
      {rule.enabled && channels.length > 0 && reachable.length === 0 && (
        <Alert variant="warning">
          <AlertDescription>
            {rule.recipients.length === 0 ? "Nobody is told yet. Pick a Channel above." : "Every Channel picked is off."} Events are still recorded in Activity.
          </AlertDescription>
        </Alert>
      )}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
        <span className="font-medium" id={`${rule.id}-cooldown`}>
          Cooldown
        </span>
        <Select value={String(rule.cooldownSeconds)} onValueChange={(v) => save({ cooldownSeconds: Number(v) })} disabled={saving}>
          <SelectTrigger size="sm" className="w-40" aria-labelledby={`${rule.id}-cooldown`}>
            <SelectValue>{cooldownLabel(rule.cooldownSeconds)}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {cooldowns.map((c) => (
              <SelectItem key={c.seconds} value={String(c.seconds)}>
                {c.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <span className="min-w-0 basis-full text-muted-foreground sm:flex-1 sm:basis-0">
          {rule.cooldownSeconds === 0
            ? "Every Event is sent."
            : `After it tells you about something, it stays quiet about that thing for ${cooldownLabel(rule.cooldownSeconds)}.`}
          {rule.batches && " Several within 10 minutes go out as one message."}
        </span>
      </div>
    </li>
  )
}

/**
 * The Rules tab: the built-in Rules as sentences, each with an on/off switch, the Channels
 * it tells and its cooldown. Wrapped in a WriteGate by the page, so a user who can't change
 * Rules sees them with every control disabled.
 */
export function RulesTab() {
  const queryClient = useQueryClient()
  const rules = useQuery({ queryKey: rulesKey, queryFn: ({ signal }) => fetchNotificationRules(signal) })
  const channels = useQuery({ queryKey: ["notification-channels"], queryFn: ({ signal }) => fetchChannels(signal) })
  const save = useMutation({
    mutationFn: ({ id, update }: { id: string; update: NotificationRuleUpdate }) => updateNotificationRule(id, update),
    onSuccess: (rule) => queryClient.setQueryData<NotificationRule[]>(rulesKey, (old) => old?.map((r) => (r.id === rule.id ? rule : r))),
  })

  if (rules.isPending || channels.isPending) return <SectionSkeleton rows={3} />
  if (rules.isError) return <QueryError title="Couldn't load the Rules" error={rules.error} />
  if (channels.isError) return <QueryError title="Couldn't load the Channels" error={channels.error} />
  if (rules.data.length === 0) {
    return (
      <EmptyState icon={ListChecks} title="No Rules">
        <p>The built-in Rules are created when Flowmon starts.</p>
      </EmptyState>
    )
  }
  return (
    <div className="flex flex-col gap-4">
      <p className="max-w-prose text-sm text-muted-foreground">
        What Flowmon watches, and whom it tells. A Channel you add later isn't added to a Rule by itself: pick it here.
      </p>
      {save.isError && (
        <Alert variant="destructive">
          <AlertDescription>{save.error.message}</AlertDescription>
        </Alert>
      )}
      <ul className="flex flex-col gap-3">
        {rules.data.map((r) => (
          <RuleCard
            key={r.id}
            rule={r}
            channels={channels.data}
            saving={save.isPending && save.variables?.id === r.id}
            save={(update) => save.mutate({ id: r.id, update })}
          />
        ))}
      </ul>
    </div>
  )
}
