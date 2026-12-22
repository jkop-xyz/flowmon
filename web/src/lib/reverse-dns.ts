import { useQuery } from "@tanstack/react-query"

import { type ReverseDNSName } from "@/lib/api"
import { reverseDNSQuery } from "@/lib/queries"

/**
 * Reverse DNS names for the addresses on screen. The server answers from its cache and
 * resolves the rest in the background, so this asks again while any are pending.
 */
export function useReverseDNS(ips: string[]): Record<string, ReverseDNSName> {
  const unique = [...new Set(ips)].sort().slice(0, 200)
  // not dimmed: names for rows that draw themselves
  const query = useQuery(reverseDNSQuery(unique))
  return query.data?.names ?? {}
}
