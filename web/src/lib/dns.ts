import { useQuery } from "@tanstack/react-query"

import { fetchDNS } from "@/lib/api"
import { resolveRange, useTimeRange } from "@/lib/time-range"

/** The DNS lookups of the page's time range: all of them, a Local Host's, or a name's and the names under it. */
export function useDNS(opts: { host?: string; domain?: string }) {
  const { range } = useTimeRange()
  return useQuery({
    queryKey: ["dns", range.value, opts.host, opts.domain],
    queryFn: ({ signal }) => fetchDNS(resolveRange(range), opts, signal),
    refetchInterval: 30_000,
    // dimmed by the pages and cards that draw it (their `refreshing`)
    placeholderData: (previous) => previous,
  })
}
