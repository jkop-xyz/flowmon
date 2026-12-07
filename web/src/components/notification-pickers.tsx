import { Link } from "react-router"

import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import type { Channel } from "@/lib/api"
import { cooldownLabel, cooldowns } from "@/lib/rule-fields"
import { cn } from "@/lib/utils"

/** Picks the Channels a Rule sends to: one toggle each, and a shortcut for all of them. */
export function ChannelPicker({
  id,
  channels,
  chosen,
  onChange,
}: {
  id: string
  channels: Channel[]
  chosen: string[]
  onChange: (ids: string[]) => void
}) {
  const set = new Set(chosen)
  const toggle = (cid: string) => onChange(channels.map((c) => c.id).filter((c) => (c === cid ? !set.has(cid) : set.has(c))))
  const all = channels.length > 0 && channels.every((c) => set.has(c.id))
  return (
    <div className="flex flex-col gap-2">
      <span className="text-sm font-medium" id={`${id}-recipients`}>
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
        <div role="group" aria-labelledby={`${id}-recipients`} className="flex flex-wrap items-center gap-2">
          {channels.map((c) => (
            <button
              key={c.id}
              type="button"
              aria-pressed={set.has(c.id)}
              onClick={() => toggle(c.id)}
              className={cn(
                "inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-sm transition-colors disabled:cursor-not-allowed disabled:opacity-60",
                set.has(c.id) ? "border-area bg-area/10 font-medium text-foreground" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {c.name}
              {!c.enabled && <span className="text-xs text-muted-foreground">(off)</span>}
            </button>
          ))}
          <Button type="button" size="sm" variant="ghost" disabled={all} onClick={() => onChange(channels.map((c) => c.id))}>
            All Channels
          </Button>
        </div>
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
