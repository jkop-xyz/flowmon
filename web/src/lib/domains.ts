import { useQuery } from "@tanstack/react-query"

import { useExporterFilter } from "@/lib/exporter-filter"
import { domainsQuery } from "@/lib/queries"
import { useTimeRange } from "@/lib/time-range"

/** Whether domains are worth a card: a DNS source exists, or traffic was named before. */
export function useDomainsShown() {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  // dimmed by the cards that draw it
  const query = useQuery(domainsQuery(range, exporter))
  return query.data ? query.data.dnsSources > 0 || query.data.result.items.length > 0 : false
}

