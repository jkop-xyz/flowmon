import { useQuery } from "@tanstack/react-query"
import { X } from "lucide-react"
import { Link, useLocation } from "react-router"

import { QueryError, SectionSkeleton } from "@/components/page"
import { TopList } from "@/components/top-list"
import { Button } from "@/components/ui/button"
import { fetchTop, type TopDimension, type WANLoad } from "@/lib/api"
import { offloadId } from "@/lib/anchors"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatBitsPerSecond, formatWindow } from "@/lib/format"
import { windowSearch } from "@/lib/time-range"
import { flowShare, windowCoverage } from "@/lib/wan-usage"
import type { Selection } from "@/lib/chart-selection"

/** Below this share of the counters' traffic, Flows are said to miss a lot. */
const lowShare = 0.6

const lists: { dimension: TopDimension; title: string; what: string }[] = [
  { dimension: "hosts", title: "Local Hosts", what: "Local Hosts" },
  { dimension: "remotes", title: "Remote IPs", what: "Remote IPs" },
  { dimension: "ports", title: "Service Ports", what: "Service Ports" },
]

function WindowList({
  dimension,
  title,
  what,
  window,
  search,
  wan,
}: (typeof lists)[number] & { window: Selection; search: string; wan: WANLoad }) {
  const { exporter: picked } = useExporterFilter()
  // The line's own Exporter, like the coverage, unless one is picked; with several WAN
  // Exporters the lists can't be narrowed to them, so they cover every Exporter.
  const exporter = picked || (wan.exporters.length === 1 ? wan.exporters[0] : "")
  const query = useQuery({
    queryKey: ["wan-window-top", dimension, window.from, window.to, exporter],
    queryFn: ({ signal }) =>
      fetchTop(dimension, { from: new Date(window.from), to: new Date(window.to), exporter }, signal, 5, { internet: true }),
  })
  return (
    <section className="flex min-w-0 flex-col gap-2">
      <h3 className="text-sm font-medium">{title}</h3>
      {query.isPending ? (
        <SectionSkeleton rows={5} />
      ) : query.isError ? (
        <QueryError title={`Couldn't load the busiest ${what}`} error={query.error} />
      ) : (
        <TopList dimension={dimension} items={query.data.result.items} search={search} />
      )}
    </section>
  )
}

/** Who used the WAN line in a window picked on its chart: how much Flows account for, and the busiest hosts, Remote IPs and ports. */
export function WANWindow({
  wan,
  window,
  onClear,
  onShowEverywhere,
}: {
  wan: WANLoad
  window: Selection
  onClear: () => void
  onShowEverywhere: () => void
}) {
  const location = useLocation()
  const from = new Date(window.from)
  const to = new Date(window.to)
  const search = windowSearch(location.search, from, to)
  const coverage = windowCoverage(wan, window.from, window.to)
  const share = flowShare(coverage)
  const stillArriving = wan.flowsIncompleteFrom !== undefined && window.to > new Date(wan.flowsIncompleteFrom).getTime()
  return (
    <div className="flex min-w-0 flex-col gap-4 rounded-md border p-3 sm:p-4" aria-live="polite">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-medium">Who used the line, {formatWindow(from, to)}</h3>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" asChild>
            <Link to={{ pathname: "/flows", search }}>Open in Flow Explorer</Link>
          </Button>
          <Button size="sm" variant="outline" onClick={onShowEverywhere}>
            Show this window everywhere
          </Button>
          <Button size="icon-sm" variant="ghost" onClick={onClear} aria-label="Clear the selection" title="Clear (Esc)">
            <X />
          </Button>
        </div>
      </div>
      <div className="text-sm text-muted-foreground">
        {!wan.flows ? (
          <p>Flows coverage isn't available: no Exporter sends Flows for the WAN yet.</p>
        ) : (
          <>
            <p>
              Flows account for {formatBitsPerSecond(coverage.flowDownBps)} of {formatBitsPerSecond(coverage.downBps)}{" "}
              downloaded and {formatBitsPerSecond(coverage.flowUpBps)} of {formatBitsPerSecond(coverage.upBps)} uploaded.
              {stillArriving && " Flows for the last few minutes may still arrive, so this can grow."}
            </p>
            {share !== undefined && share < lowShare && !stillArriving && (
              <p className="mt-1">
                The rest is traffic Traffic Flow can't see, usually hardware offload.{" "}
                <Link to={`/guide/mikrotik#${offloadId}`} className="underline underline-offset-4">
                  Read about it in the MikroTik guide
                </Link>
                .
              </p>
            )}
          </>
        )}
      </div>
      <div className="grid min-w-0 gap-4 md:grid-cols-3">
        {lists.map((l) => (
          <WindowList key={l.dimension} {...l} window={window} search={search} wan={wan} />
        ))}
      </div>
      <p className="text-xs text-muted-foreground">Only traffic with a Remote IP counts here, so traffic inside your network doesn't rank.</p>
    </div>
  )
}
