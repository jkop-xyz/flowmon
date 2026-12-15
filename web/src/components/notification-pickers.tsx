import { useQuery } from "@tanstack/react-query"
import { User } from "lucide-react"
import { Link } from "react-router"

import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { fetchNotificationUsers, userRecipient, type Channel } from "@/lib/api"
import { userNote } from "@/lib/channels"
import { cooldownLabel, cooldowns } from "@/lib/rule-fields"
import { cn } from "@/lib/utils"

/**
 * Picks the Recipients of a Rule or Report: the Channels, one toggle each with a shortcut for
 * all of them, and the users, whose messages go to the Channels and email address they chose
 * on their profile. A user who would get nothing is marked, and says so below.
 */
export function ChannelPicker({
  id,
  channels,
  chosen,
  onChange,
  logs,
}: {
  id: string
  channels: Channel[]
  chosen: string[]
  onChange: (ids: string[]) => void
  /** The Rule's messages carry Log Lines: a user who can't read logs gets none, and a Channel gives them to all who read it. */
  logs?: boolean
}) {
  const users = useQuery({ queryKey: ["notification-users"], queryFn: ({ signal }) => fetchNotificationUsers(signal) }).data ?? []
  const set = new Set(chosen)
  const everyone = [...channels.map((c) => c.id), ...users.map((u) => userRecipient(u.id))]
  // The order is the order shown, so a toggle never reorders what was chosen.
  const toggle = (rid: string) => onChange(everyone.filter((c) => (c === rid ? !set.has(rid) : set.has(c))))
  const all = channels.length > 0 && channels.every((c) => set.has(c.id))
  const chip = (pressed: boolean) =>
    cn(
      "inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-sm transition-colors disabled:cursor-not-allowed disabled:opacity-60",
      pressed ? "border-primary bg-primary/10 font-medium text-foreground" : "text-muted-foreground hover:text-foreground",
    )
  const silent = users.filter((u) => set.has(userRecipient(u.id)) && userNote(u))
  const blind = logs ? users.filter((u) => set.has(userRecipient(u.id)) && !u.readsLogs) : []
  const sharedChosen = logs && channels.some((c) => set.has(c.id))
  return (
    <div className="flex flex-col gap-2">
      <span className="text-sm font-medium" id={`${id}-recipients`}>
        Tell
      </span>
      {channels.length === 0 && users.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          No Channels yet.{" "}
          <Link to="/notifications/channels" className="underline underline-offset-4">
            Add one
          </Link>{" "}
          to get messages.
        </p>
      ) : (
        <div role="group" aria-labelledby={`${id}-recipients`} className="flex flex-wrap items-center gap-2">
          {channels.map((c) => (
            <button key={c.id} type="button" aria-pressed={set.has(c.id)} onClick={() => toggle(c.id)} className={chip(set.has(c.id))}>
              {c.name}
              {!c.enabled && <span className="text-xs text-muted-foreground">(off)</span>}
            </button>
          ))}
          {channels.length > 0 && (
            <Button type="button" size="sm" variant="ghost" disabled={all} onClick={() => onChange([...new Set([...chosen, ...channels.map((c) => c.id)])])}>
              All Channels
            </Button>
          )}
          {users.map((u) => {
            const rid = userRecipient(u.id)
            return (
              <button key={rid} type="button" aria-pressed={set.has(rid)} onClick={() => toggle(rid)} className={chip(set.has(rid))}>
                <User className="size-3.5" aria-hidden />
                {u.username}
                {userNote(u) && <span className="text-xs text-muted-foreground">({u.disabled ? "disabled" : "no settings"})</span>}
              </button>
            )
          })}
        </div>
      )}
      {silent.map((u) => (
        <p key={u.id} className="text-sm text-muted-foreground">
          {u.username} {userNote(u)}, so they get nothing from this.{" "}
          {!u.disabled && "They set up where to be reached on their profile."}
        </p>
      ))}
      {blind.map((u) => (
        <p key={`logs-${u.id}`} className="text-sm text-muted-foreground">
          {u.username} can't read logs, so they get nothing from this Rule.
        </p>
      ))}
      {sharedChosen && (
        <p className="text-sm text-muted-foreground">Its messages carry log lines. A Channel gives them to everyone who reads it, whether or not they can read logs in Flowmon.</p>
      )}
    </div>
  )
}

/** Picks how long a Rule stays quiet about a subject after it told you. */
export function CooldownSelect({ id, value, onChange, disabled }: { id: string; value: number; onChange: (seconds: number) => void; disabled?: boolean }) {
  return (
    <Select value={String(value)} onValueChange={(v) => onChange(Number(v))} disabled={disabled}>
      <SelectTrigger size="sm" className="w-40" aria-labelledby={id}>
        <SelectValue>{cooldownLabel(value)}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        {cooldowns.map((c) => (
          <SelectItem key={c.seconds} value={String(c.seconds)}>
            {c.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}
