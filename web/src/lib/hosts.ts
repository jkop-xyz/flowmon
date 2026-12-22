import { useQuery, useQueryClient } from "@tanstack/react-query"

import { hostLabelsQuery, roots } from "@/lib/queries"

export function useHostLabels() {
  return useQuery(hostLabelsQuery())
}

/** The Local Host page of an address or Host Label prefix. */
export const hostPath = (host: string) => `/hosts/${host}`

/** Where a Local Host's name links: its Device's page when it has one, else its own. */
export const localHostPath = (address: string, mac?: string) => (mac ? `/devices/${mac}` : hostPath(address))

/** After a label changes, every Host Name and host grouping on screen may be stale. */
export function useLabelInvalidation() {
  const client = useQueryClient()
  return () => {
    for (const key of [roots.hostLabels, roots.hostNames, roots.top, roots.hostSummary, roots.hostTraffic, roots.hostRemoteIPs]) {
      void client.invalidateQueries({ queryKey: key })
    }
  }
}
