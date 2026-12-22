import { useQuery } from "@tanstack/react-query"

import { fetchDNS, fetchNetworkOverview, fetchRouterOS, fetchUsageNow } from "@/lib/api"
import { resolveRange, useTimeRange, type TimeRange, pollEvery } from "@/lib/time-range"

/** The Overview's SNMP side: WAN load, each device's health and interface problems. */
export function useNetworkOverview() {
  const { range } = useTimeRange()
  return useQuery({
    queryKey: ["overview-network", range.value],
    queryFn: ({ signal }) => fetchNetworkOverview(resolveRange(range), signal),
    refetchInterval: pollEvery(range, 30_000),
    // dimmed by the cards that draw it
    placeholderData: (previous) => previous,
  })
}

/** Who is using the internet now. */
export function useUsageNow() {
  return useQuery({ queryKey: ["usage-now"], queryFn: ({ signal }) => fetchUsageNow(signal), refetchInterval: 30_000 })
}

/** What each SNMP device runs, the newest RouterOS, and MikroTik's security notices. */
export function useRouterOS() {
  return useQuery({ queryKey: ["overview-routeros"], queryFn: ({ signal }) => fetchRouterOS(signal), refetchInterval: 5 * 60_000 })
}

/** How full a line is, 0 to 1 and more; undefined without a line speed. */
export function lineShare(bps: number, line: number) {
  return line > 0 ? bps / line : undefined
}

/** The network's DNS lookups in the range; the DNS page and the Overview share it. */
export const dnsQuery = (range: TimeRange) => ({
  queryKey: ["dns", range.value, undefined, undefined],
  queryFn: ({ signal }: { signal: AbortSignal }) => fetchDNS(resolveRange(range), {}, signal),
  refetchInterval: pollEvery(range, 30_000),
  // dimmed by the cards that draw it
  placeholderData: (previous: Awaited<ReturnType<typeof fetchDNS>> | undefined) => previous,
})
