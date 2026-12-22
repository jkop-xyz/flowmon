import { useQueryClient } from "@tanstack/react-query"
import { BellOff, BellRing } from "lucide-react"

import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { useCan } from "@/hooks/use-can"
import { muteNotifications, unmuteNotifications, type MuteLength } from "@/lib/api"
import { muteEnds, useMutes } from "@/lib/mutes"
import { useSaveMutation } from "@/lib/query-client"
import { notificationMutesQuery } from "@/lib/queries"

const lengths: { value: MuteLength; label: string }[] = [
  { value: "1h", label: "For 1 hour" },
  { value: "1d", label: "For 1 day" },
  { value: "1w", label: "For 1 week" },
  { value: "forever", label: "Until I unmute it" },
]

/**
 * Mutes what messages are about (a Device) for a while, or lifts the mute. Events are still
 * recorded while it lasts. Not shown to a user who can't mute.
 */
export function MuteButton({ subject, name, compact = false }: { subject: string; name: string; compact?: boolean }) {
  const can = useCan("notifications:mute")
  const mutes = useMutes()
  const queryClient = useQueryClient()
  const refresh = () => void queryClient.invalidateQueries({ queryKey: notificationMutesQuery().queryKey })
  const mute = useSaveMutation({
    mutationFn: (length: MuteLength) => muteNotifications(subject, length),
    onSuccess: refresh,
  }, {
    success: `${name} muted. Its events are still recorded.`,
    undo: async () => {
      await unmuteNotifications(subject)
      refresh()
    },
    failed: `Couldn't mute ${name}`,
  })
  const unmute = useSaveMutation({
    mutationFn: () => unmuteNotifications(subject),
    onSuccess: refresh,
  }, { success: `${name} unmuted.`, failed: `Couldn't unmute ${name}` })
  const current = mutes[subject]
  if (!can) return null

  if (current) {
    return (
      <Button
        size="sm"
        variant="outline"
        disabled={unmute.isPending}
        onClick={() => unmute.mutate()}
        title={`${name} is muted ${muteEnds(current)}`}
        aria-label={`Unmute ${name}`}
      >
        <BellRing />
        <span className={compact ? "sr-only sm:not-sr-only" : undefined}>Unmute</span>
      </Button>
    )
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size="sm" variant="outline" disabled={mute.isPending} aria-label={`Mute ${name}`}>
          <BellOff />
          <span className={compact ? "sr-only sm:not-sr-only" : undefined}>Mute</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-52">
        <DropdownMenuLabel>Mute messages about {name}</DropdownMenuLabel>
        {lengths.map((l) => (
          <DropdownMenuItem key={l.value} onSelect={() => mute.mutate(l.value)}>
            {l.label}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
