import { useQuery } from "@tanstack/react-query"

import { fetchExporters } from "@/lib/api"

export function useExporters() {
  return useQuery({ queryKey: ["exporters"], queryFn: ({ signal }) => fetchExporters(signal), refetchInterval: 15_000 })
}
