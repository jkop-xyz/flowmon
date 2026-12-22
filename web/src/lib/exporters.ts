import { useQuery } from "@tanstack/react-query"

import { exportersQuery } from "@/lib/queries"

export function useExporters() {
  return useQuery(exportersQuery())
}
