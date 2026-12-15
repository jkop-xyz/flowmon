import { useEffect } from "react"
import { useLocation } from "react-router"

import { RowList } from "@/components/collapsible-row"
import { Page, QueryError, SectionSkeleton } from "@/components/page"
import { SourceKindRow } from "@/components/source-kind-row"
import { ExportersRow } from "@/pages/exporters-page"
import { ofKind, useAttention } from "@/lib/attention"
import { useExporters } from "@/lib/exporters"
import { decodeHash } from "@/lib/rows"
import { classificationHistoryId, exporterId, exportersAnchor } from "@/lib/anchors"
import { kindAnchor, sections, sourceTotals, useSources } from "@/lib/sources"
import { cn } from "@/lib/utils"

/**
 * Is everything still sending? One row for the Exporters and one per kind of Data Source, under
 * a heading each. Rows are closed unless one needs a look or a link points at it.
 */
export function SourcesPage() {
  const query = useSources()
  const exporters = useExporters()
  const attention = useAttention()
  // Rows move as the Exporters and the list load, so a link to a row scrolls once both have.
  const { hash, key } = useLocation()
  const loaded = query.isSuccess && !exporters.isPending
  useEffect(() => {
    const anchored = [kindAnchor(""), exporterId(""), classificationHistoryId(""), exportersAnchor].some((prefix) =>
      hash.startsWith(`#${prefix}`),
    )
    if (loaded && anchored) document.getElementById(decodeHash(hash).slice(1))?.scrollIntoView()
  }, [hash, key, loaded])

  if (query.isPending)
    return (
      <Page>
        <SectionSkeleton rows={5} />
      </Page>
    )
  if (query.isError)
    return (
      <Page>
        <QueryError title="Couldn't load the Data Sources" error={query.error} />
      </Page>
    )

  const { kinds, sources } = query.data
  const now = query.dataUpdatedAt
  const totals = sourceTotals(sources, exporters.data?.exporters ?? [], now)
  const waiting = ofKind(attention, "exporter-waiting").length
  const noWan = ofKind(attention, "exporter-no-wan").length
  return (
    <Page>
      <p className="-mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-muted-foreground">
        <span>
          <b className="font-semibold text-foreground">{totals.sources}</b> {totals.sources === 1 ? "source" : "sources"}
        </span>
        <span>{totals.collecting} collecting</span>
        <span className={cn(totals.failing > 0 && "font-medium text-destructive")}>{totals.failing} failing</span>
        {waiting > 0 && <span className="font-medium text-warning-foreground">{waiting} waiting for approval</span>}
        {noWan > 0 && <span className="font-medium text-warning-foreground">{noWan} without a WAN Interface</span>}
      </p>
      {sections(kinds).map((section) => (
        <section key={section.title} className="flex flex-col gap-2">
          <h2 className="px-0.5 text-xs font-semibold tracking-wide text-muted-foreground uppercase">{section.title}</h2>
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
        </section>
      ))}
    </Page>
  )
}
