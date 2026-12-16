import { useQuery } from "@tanstack/react-query"

import { useCan } from "@/hooks/use-can"
import { formatNumber } from "@/lib/format"
import { fetchLogCount } from "@/lib/logs"
import { resolveRange, useTimeRange } from "@/lib/time-range"

/** How many Log Lines mention an address in the range, or undefined where there is no Log Lines tab (no access, Log Store off). */
export function useMentionLogCount(ip: string) {
  const allowed = useCan("logs:read")
  const { range } = useTimeRange()
  const count = useQuery({
    queryKey: ["log-count", "mention", ip, range.value],
    queryFn: ({ signal }) => {
      const w = resolveRange(range)
      return fetchLogCount(new URLSearchParams({ mention: ip, from: w.from.toISOString(), to: w.to.toISOString() }), signal)
    },
    enabled: allowed,
    refetchInterval: 60_000,
    // dimmed by the Log lines card (its `refreshing`)
    placeholderData: (previous) => previous,
  })
  if (!allowed || count.isError) return undefined
  return count
}

/** The tab count for the Log lines of a Remote IP: "" while counting, "≥ n" when the count was cut short. */
export function logCountLabel(count: NonNullable<ReturnType<typeof useMentionLogCount>>): string {
  if (!count.data) return ""
  return `${count.data.cutShort.length > 0 ? "≥ " : ""}${formatNumber(count.data.count)}`
}
