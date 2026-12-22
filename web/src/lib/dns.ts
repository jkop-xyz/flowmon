import { useQuery } from "@tanstack/react-query"

import { useTimeRange } from "@/lib/time-range"
import { dnsQuery } from "@/lib/queries"

/** The DNS lookups of the page's time range: all of them, a Local Host's, or a name's and the names under it. */
export function useDNS(opts: { host?: string; domain?: string }) {
  const { range } = useTimeRange()
  // dimmed by the pages and cards that draw it (their `refreshing`)
  return useQuery(dnsQuery(range, opts))
}
