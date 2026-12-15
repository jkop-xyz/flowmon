import { useQueries } from "@tanstack/react-query"

import { fetchInterfaces, type DataSource, type ExporterStatus, type InterfacesResponse } from "@/lib/api"
import { exporterId } from "@/lib/anchors"
import { useExporters } from "@/lib/exporters"
import { sourcesLink, useSources } from "@/lib/sources"

/** Something that needs a person: what it is, what to call it, and where to deal with it. */
export type AttentionItem =
  | {
      /** A new router whose Flows Flowmon drops until it is approved. */
      kind: "exporter-waiting"
      subject: string
      href: string
      address: string
      droppedRecords: number
    }
  | {
      /** An approved router classified by interface, with no WAN Interface marked. */
      kind: "exporter-no-wan"
      subject: string
      href: string
      address: string
    }
  | {
      /** A Data Source that can't collect. */
      kind: "source-failing"
      subject: string
      href: string
      sourceKind: string
      error?: string
    }

export type AttentionKind = AttentionItem["kind"]

export type AttentionInputs = {
  exporters: ExporterStatus[]
  sources: DataSource[]
  /** Each approved Exporter's Interfaces by address, for those loaded so far. */
  interfaces: Record<string, InterfacesResponse | undefined>
}

const exporterLink = (address: string) => `/sources#${exporterId(address)}`

/** Whether Flows from this Exporter are sorted by Interface Role, so its Interfaces decide what counts as WAN. */
const sortsByInterface = (e: ExporterStatus) =>
  e.approval === "approved" && e.role === "edge" && e.classificationMode === "interface"

/** An Exporter that sorts Flows by Interface Role has no WAN Interface marked, so they fall back to addresses. */
function lacksWan(e: ExporterStatus, interfaces?: InterfacesResponse) {
  return (
    sortsByInterface(e) &&
    !!interfaces?.hasInterfaceNumbers &&
    !interfaces.interfaces.some((i) => i.role === "wan")
  )
}

/** Every problem that needs a person, most urgent first: Flows dropped, Flows misclassified, a source failing. */
export function attentionItems({ exporters, sources, interfaces }: AttentionInputs): AttentionItem[] {
  const named = (e: ExporterStatus) => e.name || e.address
  return [
    ...exporters
      .filter((e) => e.approval === "pending")
      .map(
        (e): AttentionItem => ({
          kind: "exporter-waiting",
          subject: named(e),
          href: exporterLink(e.address),
          address: e.address,
          droppedRecords: e.pendingDroppedRecords,
        }),
      ),
    ...exporters
      .filter((e) => lacksWan(e, interfaces[e.address]))
      .map(
        (e): AttentionItem => ({
          kind: "exporter-no-wan",
          subject: named(e),
          href: exporterLink(e.address),
          address: e.address,
        }),
      ),
    ...sources
      .filter((s) => s.health.state === "failing")
      .map(
        (s): AttentionItem => ({
          kind: "source-failing",
          subject: s.name,
          href: sourcesLink(s.kind, s.id),
          sourceKind: s.kind,
          error: s.health.error,
        }),
      ),
  ]
}

/** The items of one kind, typed as that kind. */
export function ofKind<K extends AttentionKind>(items: AttentionItem[], kind: K) {
  return items.filter((i): i is Extract<AttentionItem, { kind: K }> => i.kind === kind)
}

/**
 * What needs attention now, from the queries the Sources page uses. The Interfaces of approved
 * Exporters share their cache with the Interfaces section, so opening a row costs no extra request.
 */
export function useAttention() {
  const exporters = useExporters().data?.exporters
  const sources = useSources().data?.sources
  const sortedByInterface = (exporters ?? []).filter(sortsByInterface)
  const loaded = useQueries({
    queries: sortedByInterface.map((e) => ({
      queryKey: ["interfaces", e.address],
      queryFn: ({ signal }: { signal: AbortSignal }) => fetchInterfaces(e.address, signal),
      refetchInterval: 30_000,
    })),
  })
  const interfaces = Object.fromEntries(sortedByInterface.map((e, i) => [e.address, loaded[i].data]))
  return attentionItems({ exporters: exporters ?? [], sources: sources ?? [], interfaces })
}
