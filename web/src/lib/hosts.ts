import { useQuery, useQueryClient } from "@tanstack/react-query"

import { fetchHostLabels } from "@/lib/api"

export function useHostLabels() {
  return useQuery({ queryKey: ["host-labels"], queryFn: ({ signal }) => fetchHostLabels(signal) })
}

/** The Local Host page of an address or Host Label prefix. */
export const hostPath = (host: string) => `/hosts/${host}`

/** Where a Local Host's name links: its Device's page when it has one, else its own. */
export const localHostPath = (address: string, mac?: string) => (mac ? `/devices/${mac}` : hostPath(address))

/** After a label changes, every Host Name and host grouping on screen may be stale. */
export function useLabelInvalidation() {
  const client = useQueryClient()
  return () => {
    for (const key of ["host-labels", "host-names", "top", "host-summary", "host-traffic", "host-remote-ips"]) {
      void client.invalidateQueries({ queryKey: [key] })
    }
  }
}
