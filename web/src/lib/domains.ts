import { useQuery } from "@tanstack/react-query"

import { fetchDomains } from "@/lib/api"
import { useExporterFilter } from "@/lib/exporter-filter"
import { resolveRange, useTimeRange, type TimeRange, pollEvery } from "@/lib/time-range"

export const domainsQuery = (range: TimeRange, exporter: string, host?: string) => ({
  queryKey: ["domains", range.value, exporter, host],
  queryFn: ({ signal }: { signal: AbortSignal }) => fetchDomains({ ...resolveRange(range), exporter }, { host }, signal),
  refetchInterval: pollEvery(range, 60_000),
  // dimmed by the cards that draw it
  placeholderData: (previous: Awaited<ReturnType<typeof fetchDomains>> | undefined) => previous,
})

/** Whether domains are worth a card: a DNS source exists, or traffic was named before. */
export function useDomainsShown() {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const query = useQuery(domainsQuery(range, exporter))
  return query.data ? query.data.dnsSources > 0 || query.data.result.items.length > 0 : false
}

