import { useQuery } from "@tanstack/react-query"

import { fetchSources, type SourceCategory, type SourceKind } from "@/lib/api"

export const sourcesKey = ["sources"]

export function useSources() {
  return useQuery({ queryKey: sourcesKey, queryFn: ({ signal }) => fetchSources(signal), refetchInterval: 15_000 })
}

/** What a kind of source is called in lists: "SNMP devices" rather than "SNMP device". */
export function kindPlural(k: SourceKind) {
  return k.name === "snmp" ? "SNMP devices" : k.title
}

/** The page section of one kind's sources. */
export const kindAnchor = (kind: string) => `kind-${kind}`

/** Where a kind's sources are on the Sources page: with one picked, or "new" for its add form. */
export function sourcesLink(kind: string, source?: string) {
  const query = source ? `?${new URLSearchParams({ [kind]: source })}` : ""
  return `/sources${query}#${kindAnchor(kind)}`
}

/** The headings of the Sources page, in order. A kind sits under the heading of its category. */
export const categories: { name: SourceCategory; title: string }[] = [
  { name: "enrichment", title: "Enrichment" },
  { name: "logs", title: "Logs" },
]
