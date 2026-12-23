import { parsePath, type Path, type To } from "react-router"

/**
 * Which part of the URL's query belongs to every page, and which to one page. The time range and the
 * Exporter are picked once and follow the person everywhere. Every other key (a filter, a tab, a page
 * number) means something only to the page that wrote it, so it stays behind: another page may read
 * the same name as something else. A link that wants one on the page it opens names it itself.
 *
 * `Link`, `NavLink` and `Navigate` (components/link.tsx) and `useNavigate` (hooks/use-navigate.ts)
 * apply this to every address, so a link names only what is its own. The lint keeps react-router's out.
 */

/** The time range: a preset, or a window's two ends. They go together. */
const rangeKeys = ["range", "from", "to"] as const

const sharedKeys = [...rangeKeys, "exporter"] as const
type SharedKey = (typeof sharedKeys)[number]

/** The page number of a list. It counts in the time range and Exporter it was picked under. */
export const pageParam = "page"

function sharedOf(search: string): URLSearchParams {
  const from = new URLSearchParams(search)
  const shared = new URLSearchParams()
  for (const key of sharedKeys) {
    const value = from.get(key)
    if (value) shared.set(key, value)
  }
  return shared
}

/** The query `search` with only what every page shares. */
export const sharedSearch = (search: string): string => sharedOf(search).toString()

/**
 * `params` with shared keys set, or removed where undefined. That makes the page's list another one,
 * so it starts at its first page.
 */
export function withShared(params: URLSearchParams, changes: Partial<Record<SharedKey, string | undefined>>): URLSearchParams {
  const next = new URLSearchParams(params)
  for (const [key, value] of Object.entries(changes)) {
    if (value) next.set(key, value)
    else next.delete(key)
  }
  next.delete(pageParam)
  return next
}

/**
 * Where a link goes from a page whose query is `current`: the address it names, with the page's time
 * range and Exporter. What the link names itself wins. One with a time range of its own (an Event's,
 * a log line's) is about that moment and goes as it is, with no Exporter it doesn't name: that could
 * hide what it points at. An anchor on the same page keeps the whole query.
 */
export function carryShared(to: To, current: string): Partial<Path> {
  const path = typeof to === "string" ? parsePath(to) : to
  if (path.pathname === undefined && path.search === undefined) return { ...path, search: current }
  const own = new URLSearchParams(path.search)
  if (rangeKeys.some((key) => own.has(key))) return path
  const shared = sharedOf(current)
  for (const key of own.keys()) shared.delete(key)
  const search = [shared.toString(), path.search?.replace(/^\?/, "")].filter(Boolean).join("&")
  return { ...path, search: search && `?${search}` }
}
