import { useQuery } from "@tanstack/react-query"

import { fetchNotificationMutes, type NotificationMute } from "@/lib/api"
import { formatDateTime } from "@/lib/format"

export const mutesKey = ["notification-mutes"]

/** The mutes in effect, by subject. */
export function useMutes(): Record<string, NotificationMute> {
  const query = useQuery({
    queryKey: mutesKey,
    queryFn: ({ signal }) => fetchNotificationMutes(signal),
    refetchInterval: 60_000,
  })
  return Object.fromEntries((query.data ?? []).map((m) => [m.subject, m]))
}

/** When a mute ends, for a tooltip or a line of text. */
export function muteEnds(m: NotificationMute): string {
  return m.until ? `until ${formatDateTime(m.until)}` : "until you unmute it"
}
