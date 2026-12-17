import { useQuery } from "@tanstack/react-query"

import { useCan } from "@/hooks/use-can"
import { formatNumber } from "@/lib/format"
import { fetchLogCount } from "@/lib/logs"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"

/**
 * How many Log Lines an address is mentioned in, or a Device sent, in the range. Undefined where there
 * is no Log Lines tab (no access, or the Log Store is off); the query itself while it counts.
 */
function useLogCount(param: "mention" | "device", value: string) {
  const allowed = useCan("logs:read")
  const { range } = useTimeRange()
  const count = useQuery({
    queryKey: ["log-count", param, value, range.value],
    queryFn: ({ signal }) => {
      const w = resolveRange(range)
      return fetchLogCount(new URLSearchParams({ [param]: value, from: w.from.toISOString(), to: w.to.toISOString() }), signal)
    },
    enabled: allowed,
    refetchInterval: pollEvery(range, 60_000),
    // dimmed by the Log lines card (its `refreshing`)
    placeholderData: (previous) => previous,
  })
  if (!allowed || count.isError) return undefined
  return count
}

export const useMentionLogCount = (ip: string) => useLogCount("mention", ip)
export const useDeviceLogCount = (mac: string) => useLogCount("device", mac)

/** The tab count for a Log lines tab: "≥ n" when the count was cut short, nothing until it is known. */
export function logCountLabel(count: NonNullable<ReturnType<typeof useLogCount>>): string | undefined {
  if (!count.data) return undefined
  return `${count.data.cutShort.length > 0 ? "≥ " : ""}${formatNumber(count.data.count)}`
}
