import { AlertTriangle, Cable, ChevronRight } from "lucide-react"

import { CollectorCard } from "@/components/collector-card"
import { CollapsibleRow, RowHelp, RowList } from "@/components/collapsible-row"
import { Link } from "@/components/link"
import { EmptyState, QueryError } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { SetUpRouter } from "@/components/set-up-router"
import { Status } from "@/components/status"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Skeleton } from "@/components/ui/skeleton"
import { ApprovalBadge } from "@/pages/exporter-page"
import { type ExporterStatus } from "@/lib/api"
import { exportersAnchor, exporterPath } from "@/lib/anchors"
import { ofKind, useAttention } from "@/lib/attention"
import { useExporters } from "@/lib/exporters"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatNumber } from "@/lib/format"
import { exportersSummary, isReceiving } from "@/lib/sources"
import { useCan } from "@/hooks/use-can"

/**
 * The Exporters row of the Sources page: each router as one line that opens its page, then the
 * Collector's health. It opens by itself while an Exporter waits for approval.
 */
export function ExportersRow() {
  const { exporter: selected } = useExporterFilter()
  const query = useExporters()
  const canWrite = useCan("exporters:write")
  const noWan = new Set(ofKind(useAttention(), "exporter-no-wan").map((i) => i.address))
  const row = {
    id: exportersAnchor,
    icon: <Cable />,
    title: "Exporters",
    subtitle: "Routers and switches sending IPFIX or NetFlow",
  }

  if (query.isPending) {
    return (
      <CollapsibleRow {...row}>
        <Skeleton className="h-6 w-72" />
        <Skeleton className="h-24 w-full" />
      </CollapsibleRow>
    )
  }
  if (query.isLoadingError) {
    return (
      <CollapsibleRow {...row} attention>
        <QueryError title="Couldn't load Exporters" error={query.error} />
      </CollapsibleRow>
    )
  }

  const { droppedOverExporterLimit, maxExporters, droppedOverPendingLimit, maxPending } = query.data
  // "Now" is when the data was read, by the server's clock, so relative times and the receiving
  // badge are consistent with the snapshot, whatever the browser's clock says.
  const now = Date.parse(query.data.now)
  const summary = exportersSummary(query.data.exporters, now, noWan.size)
  // A waiting Exporter needs a decision, so it comes first, whichever Exporter the header has picked.
  const shown = query.data.exporters.filter((e) => !selected || e.address === selected || e.approval === "pending")
  const ordered = [...shown.filter((e) => e.approval === "pending"), ...shown.filter((e) => e.approval !== "pending")]

  return (
    <CollapsibleRow
      {...row}
      summary={<Status tone={summary.tone} label={summary.text} />}
      action={canWrite && <SetUpRouter listeners={query.data.listeners} />}
      attention={summary.tone === "warning"}
    >
      <RefreshError what="the Exporters" query={query} />
      <RowHelp href="/guide/mikrotik">
        An Exporter appears here as soon as its first packet arrives, with every Template it sends. Open one to approve
        it, name its Interfaces and see what it sends.
      </RowHelp>
      {ordered.length === 0 ? (
        <EmptyState icon={Cable} title="No Exporters yet">
          <p>
            Point your router's flow export (IPFIX, NetFlow v9 or v5) at this host. Use Set up a router for the address.
          </p>
        </EmptyState>
      ) : (
        <RowList>
          {ordered.map((exporter) => (
            <ExporterLine key={exporter.address} exporter={exporter} now={now} noWan={noWan.has(exporter.address)} />
          ))}
        </RowList>
      )}

      <CollectorCard status={query.data} now={now} />

      {droppedOverExporterLimit > 0 && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertTitle>Exporter limit reached</AlertTitle>
          <AlertDescription>
            {formatNumber(droppedOverExporterLimit)} datagrams from new sources were ignored because Flowmon already
            tracks {formatNumber(maxExporters)} Exporters (FLOWMON_MAX_EXPORTERS).
          </AlertDescription>
        </Alert>
      )}

      {droppedOverPendingLimit > 0 && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertTitle>Too many Exporters waiting for approval</AlertTitle>
          <AlertDescription>
            {formatNumber(droppedOverPendingLimit)} datagrams from further new sources were ignored: at most{" "}
            {formatNumber(maxPending)} Exporters can wait for approval at once. Approve or ignore the ones above.
          </AlertDescription>
        </Alert>
      )}
    </CollapsibleRow>
  )
}

/** An Exporter as one line: its name, how it is doing and how much it sent, linking to its page. */
function ExporterLine({ exporter, now, noWan }: { exporter: ExporterStatus; now: number; noWan: boolean }) {
  const name = exporter.name || exporter.address
  return (
    <div className="group/line relative flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-3 py-2 last:border-b-0 hover:bg-muted/60 has-[a:focus-visible]:ring-2 has-[a:focus-visible]:ring-ring has-[a:focus-visible]:ring-inset">
      <Link
        to={exporterPath(exporter.address)}
        aria-label={`${name}, open its page`}
        className="min-w-32 flex-1 truncate text-sm font-medium outline-none after:absolute after:inset-0 after:content-['']"
      >
        {exporter.name && <span className="mr-2">{exporter.name}</span>}
        <span className={exporter.name ? "font-mono font-normal text-muted-foreground" : "font-mono"}>{exporter.address}</span>
      </Link>
      <span className="flex items-center gap-3">
        <ApprovalBadge exporter={exporter} receiving={isReceiving(exporter, now)} />
        {noWan && <Status tone="warning" label="No WAN marked" />}
        {exporter.approval === "approved" && exporter.seen && (
          <span className="text-sm text-muted-foreground tabular-nums">{formatNumber(exporter.records)} Flows</span>
        )}
      </span>
      <ChevronRight aria-hidden className="size-4 shrink-0 text-muted-foreground" />
    </div>
  )
}
