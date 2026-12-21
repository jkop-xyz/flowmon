import { matchPath } from "react-router"

import { sourcesLink } from "@/lib/sources"

/**
 * An old address and where it goes now. `to` gets what the old address matched
 * (`:kind`, `*`) and its query string, and returns the new address. Every renamed or moved page is a row here: the router reads this table and
 * redirects.test.ts walks it.
 */
export type Redirect = {
  from: string
  to: (params: Record<string, string | undefined>, search: URLSearchParams) => string
}

export const redirects: Redirect[] = [
  // Exporters became the Sources page, which keeps every Exporter's anchor.
  { from: "/exporters", to: () => "/sources" },
  { from: "/exporters/*", to: () => "/sources" },
  { from: "/settings/collector", to: () => "/sources" },
  // A kind of Data Source left Settings for its section. ?source= was the one picked.
  {
    from: "/settings/sources/:kind",
    to: ({ kind = "" }, search) => sourcesLink(kind, search.get("source") ?? undefined),
  },
  // Learning period moved next to the Rules it holds back; Databases was renamed Stores.
  { from: "/settings/learning-period", to: () => "/notifications/rules#learning-period" },
  { from: "/settings/databases", to: () => "/settings/stores" },
  // Activity left the Notifications tabs for Monitor; System logs became Settings, Diagnostics.
  { from: "/notifications/activity", to: () => "/activity" },
  { from: "/system-logs", to: () => "/settings/diagnostics" },
  // Notifications opens on Rules, the daily screen; Channels are setup.
  { from: "/notifications", to: () => "/notifications/rules" },
]

/**
 * The new address for an old pathname, or undefined if it isn't one. A `to` that is a bare
 * path keeps the old query and anchor (/exporters?exporter=...#classification-history-...);
 * one that carries its own `?` or `#` is used as is.
 */
export function redirectTarget(pathname: string, search: string, hash: string): string | undefined {
  for (const r of redirects) {
    const m = matchPath({ path: r.from, end: true }, pathname)
    if (!m) continue
    const to = r.to(m.params, new URLSearchParams(search))
    return /[?#]/.test(to) ? to : to + search + hash
  }
  return undefined
}
