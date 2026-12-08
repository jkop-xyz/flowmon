import { useEffect } from "react"
import { Link, useLocation } from "react-router"

import { Page } from "@/components/page"
import { SourceKindPanel } from "@/components/source-kind-panel"
import { ExportersSection } from "@/pages/exporters-page"
import { useExporters } from "@/lib/exporters"
import { exporterId, exportersAnchor } from "@/lib/anchors"
import { type DataSource, type SourceKind } from "@/lib/api"
import { categories, kindAnchor, kindPlural, useSources } from "@/lib/sources"
import { cn } from "@/lib/utils"

/** Kinds under the heading of their category, in the order of `categories`; a heading without kinds is left out. */
function groupKinds(kinds: SourceKind[]) {
  return categories
    .map((c) => ({ ...c, kinds: kinds.filter((k) => k.category === c.name) }))
    .filter((c) => c.kinds.length > 0)
}

/** The worst state among sources: any failing one, else any still starting, else fine. */
function worst(sources: DataSource[]) {
  const states = sources.map((s) => s.health.state)
  return states.includes("failing") ? "bg-destructive" : states.includes("starting") ? "bg-muted-foreground" : "bg-emerald-600"
}

/**
 * Is everything still sending? Exporters first, then every Data Source under the heading of
 * its kind's category. The row of links jumps to a section, with a dot for the worst health in it.
 */
export function SourcesPage() {
  const query = useSources()
  const groups = groupKinds(query.data?.kinds ?? [])
  const sources = query.data?.sources ?? []
  const exporters = useExporters()
  // Sections move as the Exporters and the list load, so a link to an Exporter or a kind scrolls once both have.
  const { hash } = useLocation()
  const loaded = query.isSuccess && !exporters.isPending
  useEffect(() => {
    const anchored = [kindAnchor(""), exporterId(""), exportersAnchor].some((prefix) => hash.startsWith(`#${prefix}`))
    if (loaded && anchored) document.getElementById(hash.slice(1))?.scrollIntoView()
  }, [hash, loaded])
  return (
    <Page>
      <nav aria-label="Jump to" className="-mt-2 flex flex-wrap gap-1.5 text-sm">
        <JumpLink to={`#${exportersAnchor}`}>Exporters</JumpLink>
        {groups
          .flatMap((g) => g.kinds)
          .map((k) => {
            const own = sources.filter((s) => s.kind === k.name)
            return (
              <JumpLink key={k.name} to={`#${kindAnchor(k.name)}`} dot={own.length > 0 ? worst(own) : undefined}>
                {kindPlural(k)}
              </JumpLink>
            )
          })}
      </nav>
      <ExportersSection />
      {groups.map((g) => (
        <section key={g.name} className="flex flex-col gap-6">
          <h2 className="text-xl font-semibold">{g.title}</h2>
          {g.kinds.map((k) => (
            <SourceKindPanel key={k.name} kindName={k.name} />
          ))}
        </section>
      ))}
    </Page>
  )
}

function JumpLink({ to, dot, children }: { to: string; dot?: string; children: React.ReactNode }) {
  return (
    <Link to={to} className="flex items-center gap-1.5 rounded-full border px-3 py-1 hover:bg-muted">
      {dot && <span className={cn("size-2 rounded-full", dot)} />}
      {children}
    </Link>
  )
}
