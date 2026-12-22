import { useQuery } from "@tanstack/react-query"

import { type NotificationMute } from "@/lib/api"
import { formatDateTime } from "@/lib/format"
import { notificationMutesQuery } from "@/lib/queries"

/** The mutes in effect, by subject. */
export function useMutes(): Record<string, NotificationMute> {
  const query = useQuery(notificationMutesQuery())
  return Object.fromEntries((query.data ?? []).map((m) => [m.subject, m]))
}

/** When a mute ends, for a tooltip or a line of text. */
export function muteEnds(m: NotificationMute): string {
  return m.until ? `until ${formatDateTime(m.until)}` : "until you unmute it"
}
