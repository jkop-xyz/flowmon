import { useQuery } from "@tanstack/react-query"
import type { ReactNode } from "react"

import { HostActivity } from "@/components/host-activity"
import { TalkedToCard } from "@/components/talked-to"
import { HostDNSCard } from "@/pages/dns-pages"
import { useDNS } from "@/lib/dns"
import type { DetailTab } from "@/components/detail-tabs"
import { fetchHostSummary } from "@/lib/api"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatNumber } from "@/lib/format"
import { talkedToCount, useHostPeers } from "@/lib/talked-to"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"

function useHostSummary(host: string) {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  return useQuery({
    queryKey: ["host-summary", host, range.value, exporter],
    queryFn: ({ signal }) => fetchHostSummary(host, { ...resolveRange(range), exporter }, signal),
    refetchInterval: pollEvery(range, 60_000),
    // dimmed by the Activity tab's cards (their `refreshing`)
    placeholderData: (previous) => previous,
  })
}

/**
 * The tabs of a Local Host's or a Device's ("device:<mac>") page: Activity, Talked to and DNS, then
 * the Device's own (`extra`). `identity` leads the Activity tab.
 */
export function useHostTabs(host: string, extra: DetailTab[], identity?: ReactNode): DetailTab[] {
  const summary = useHostSummary(host)
  const peers = useHostPeers(host)
  const dns = useDNS({ host })
  const tabs: DetailTab[] = [
    { id: "activity", label: "Activity", content: <HostActivity host={host} summary={summary} identity={identity} /> },
    {
      id: "talked-to",
      label: "Talked to",
      count: talkedToCount(peers.data?.result),
      content: <TalkedToCard host={host} peers={peers} />,
    },
  ]
  // DNS is left out where nothing collects it and it has no lookups.
  if (dns.data && (dns.data.dnsSources > 0 || dns.data.result.queries > 0)) {
    tabs.push({ id: "dns", label: "DNS", count: `${formatNumber(dns.data.result.blocked)} blocked`, content: <HostDNSCard host={host} /> })
  }
  return [...tabs, ...extra]
}
