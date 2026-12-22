import { useQuery } from "@tanstack/react-query"

import { formatNumber } from "@/lib/format"
import { useTimeRange } from "@/lib/time-range"
import { networkOverviewQuery, routerOSQuery, usageNowQuery } from "@/lib/queries"

/** The Overview's SNMP side: WAN load, each device's health and interface problems. */
export function useNetworkOverview() {
  const { range } = useTimeRange()
  // dimmed by the cards that draw it
  return useQuery(networkOverviewQuery(range))
}

/** Who is using the internet now. */
export function useUsageNow() {
  return useQuery(usageNowQuery())
}

/** What each SNMP device runs, the newest RouterOS, and MikroTik's security notices. */
export function useRouterOS() {
  return useQuery(routerOSQuery())
}

/** A count that may be cut short: an approximate one is a floor, "at least 120", but none at all is "0", not "at least 0". */
export function countLabel({ count, approximate }: { count: number; approximate?: boolean }) {
  return approximate && count > 0 ? `at least ${formatNumber(count)}` : formatNumber(count)
}

/** How full a line is, 0 to 1 and more; undefined without a line speed. */
export function lineShare(bps: number, line: number) {
  return line > 0 ? bps / line : undefined
}
