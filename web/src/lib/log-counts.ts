import { useQuery } from "@tanstack/react-query"

import { useCan } from "@/hooks/use-can"
import { formatNumber } from "@/lib/format"
import { useTimeRange } from "@/lib/time-range"
import { logCountQuery } from "@/lib/queries"

/**
 * How many Log Lines an address is mentioned in, or a Device sent, in the range. Undefined where there
 * is no Log Lines tab (no access, or the Log Store is off); the query itself while it counts. A refresh that fails keeps the
 * last count, and the tab with it.
 */
function useLogCount(param: "mention" | "device", value: string) {
  const allowed = useCan("logs:read")
  const { range } = useTimeRange()
  // dimmed by the Log lines card (its `refreshing`)
  const count = useQuery(logCountQuery(range, param, value, allowed))
  if (!allowed || count.isLoadingError) return undefined
  return count
}

export const useMentionLogCount = (ip: string) => useLogCount("mention", ip)
export const useDeviceLogCount = (mac: string) => useLogCount("device", mac)

/** The tab count for a Log lines tab: "≥ n" when the count was cut short, nothing until it is known. */
export function logCountLabel(count: NonNullable<ReturnType<typeof useLogCount>>): string | undefined {
  if (!count.data) return undefined
  return `${count.data.cutShort.length > 0 ? "≥ " : ""}${formatNumber(count.data.count)}`
}
