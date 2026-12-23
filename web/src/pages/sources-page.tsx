import { useLocation } from "react-router"

import { RowList } from "@/components/collapsible-row"
import { Link, Navigate } from "@/components/link"
import { Page, QueryError, Section, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Skeleton } from "@/components/ui/skeleton"
import { SourceKindRow } from "@/components/source-kind-row"
import { ExportersRow } from "@/pages/exporters-page"
import { ofKind, useAttention } from "@/lib/attention"
import { useExporters } from "@/lib/exporters"
import { ArrivalReady } from "@/hooks/use-arrival"
import { legacyExporterPath } from "@/lib/anchors"
import { sections, sourceTotals, useSources } from "@/lib/sources"
import { cn } from "@/lib/utils"

/**
 * Is everything still sending? One row for the Exporters and one per kind of Data Source, under
 * a heading each. Rows are closed unless one needs a look or a link points at it.
 */
export function SourcesPage() {
  const query = useSources()
  const exporters = useExporters()
  const attention = useAttention()
  const { hash } = useLocation()

  // An Exporter's link from before it had a page ("/sources#exporter-192.0.2.1") goes to the page.
  const legacy = legacyExporterPath(hash)
  if (legacy) return <Navigate to={legacy} replace />

  if (query.isPending)
    return (
      <Page>
        <SectionSkeleton rows={5} />
      </Page>
    )
  if (query.isLoadingError)
    return (
      <Page>
        <QueryError title="Couldn't load the Data Sources" error={query.error} />
      </Page>
    )

  const { kinds, sources } = query.data
  const now = query.dataUpdatedAt
  const totals = sourceTotals(sources, exporters.data?.exporters ?? [])
  // The same list the banners and the sidebar count, so the three always agree.
  const failingItems = ofKind(attention, "source-failing")
  const failing = failingItems.length
  const waitingItems = ofKind(attention, "exporter-waiting")
  const waiting = waitingItems.length
  const noWan = ofKind(attention, "exporter-no-wan").length
  return (
    <Page>
      <RefreshError what="the Data Sources" query={query} />
      {/* The counts need both lists: with only one they read "7 sources" and then jump to "9". */}
      {exporters.isPending ? (
        <Skeleton aria-label="Counting sources" className="-mt-2 h-5 w-72" />
      ) : (
        <p className="-mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground [&>span+span]:before:mr-2 [&>span+span]:before:font-normal [&>span+span]:before:text-muted-foreground [&>span+span]:before:content-['·']">
          {/* A failed Exporters list is not "0 Exporters": say it couldn't be counted. */}
          <span>
            {!exporters.data ? (
              "Exporters couldn't be counted"
            ) : (
              <>
                <b className="font-semibold text-foreground">{totals.exporters}</b> {totals.exporters === 1 ? "Exporter" : "Exporters"}
              </>
            )}
          </span>
          <span>
            <b className="font-semibold text-foreground">{totals.dataSources}</b>{" "}
            {totals.dataSources === 1 ? "Data Source" : "Data Sources"}
          </span>
          <span className={cn(failing > 0 && "font-medium text-destructive")}>
            {failing > 0 ? (
              <Link to={failingItems[0].href} className="underline underline-offset-4">
                {failing} failing
              </Link>
            ) : (
              "0 failing"
            )}
          </span>
          {waiting > 0 && (
            <span className="font-medium text-warning-foreground">
              <Link to={waitingItems[0].href} className="underline underline-offset-4">
                {waiting} waiting for approval
              </Link>
            </span>
          )}
          {noWan > 0 && <span className="font-medium text-warning-foreground">{noWan} without a WAN Interface</span>}
        </p>
      )}
      {/* Rows move as the Exporters load, so a link to a row brings it in once they have. */}
      <ArrivalReady value={!exporters.isPending}>
      {sections(kinds).map((section) => (
        <Section key={section.title} title={section.title}>
          <RowList>
            {section.exporters && <ExportersRow />}
            {section.kinds.map((k) => (
              <SourceKindRow
                key={k.name}
                kind={k}
                kindNames={kinds.map((x) => x.name)}
                sources={sources.filter((s) => s.kind === k.name)}
                now={now}
              />
            ))}
          </RowList>
        </Section>
      ))}
      </ArrivalReady>
    </Page>
  )
}
