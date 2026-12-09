import { Building2, Clock, Globe, Laptop, Monitor, Network, Plug, Router, ScrollText, Signpost, type LucideIcon } from "lucide-react"

import { getJSON } from "@/lib/api"
import type { Permission } from "@/lib/auth"
import { emptyView, withLogView } from "@/lib/logs"

/** One thing the search box opens. */
export type SearchResult = {
  title: string
  /** The line under the title: what it is and what Flowmon knows of it. */
  detail?: string
  /** The page it opens. */
  path: string
}

/** Results of one kind, from `GET /api/search`. */
export type SearchGroup = {
  kind: string
  label: string
  results: SearchResult[]
  /** Set when the group was cut short and a list page shows the rest. */
  more?: { label: string; path: string }
}

export type SearchResponse = {
  query: string
  /** What the query was recognised as: ip, mac, cidr or text. */
  kind: "ip" | "mac" | "cidr" | "text"
  groups: SearchGroup[]
}

export function fetchSearch(query: string, signal?: AbortSignal) {
  return getJSON<SearchResponse>(`/api/search?${new URLSearchParams({ q: query })}`, signal)
}

/** The icon of each kind of result. A kind the server adds without an entry here gets the fallback. */
const kindIcons: Record<string, LucideIcon> = {
  device: Monitor,
  "local-host": Laptop,
  "remote-ip": Globe,
  network: Network,
  exporter: Router,
  "data-source": Plug,
  domain: Signpost,
  asn: Building2,
  logs: ScrollText,
  recent: Clock,
}

export const iconOfKind = (kind: string): LucideIcon => kindIcons[kind] ?? Monitor

/**
 * A kind of result the browser makes itself, because only the browser knows what the user
 * may open: it is offered to users holding `permission`. Adding a kind of result is one
 * entry here and one in `kindIcons`.
 */
export type ExtraResultKind = {
  kind: string
  label: string
  permission: Permission
  /** The result for a query, or null when the kind has nothing to offer for it. */
  build: (query: string) => SearchResult | null
}

export const extraResultKinds: ExtraResultKind[] = [
  {
    kind: "logs",
    label: "Logs",
    permission: "logs:read",
    build: (query) => ({
      title: `Search logs for “${query}”`,
      detail: "Log Lines containing it",
      path: `/logs?${withLogView(new URLSearchParams(), { ...emptyView, q: query })}`,
    }),
  },
]

/** The groups the browser adds for a query, for a user holding these permissions. */
export function extraGroups(
  query: string,
  permissions: readonly Permission[],
  kinds: readonly ExtraResultKind[] = extraResultKinds,
): SearchGroup[] {
  const text = query.trim()
  if (!text) return []
  const groups: SearchGroup[] = []
  for (const k of kinds) {
    if (!permissions.includes(k.permission)) continue
    const result = k.build(text)
    if (result) groups.push({ kind: k.kind, label: k.label, results: [result] })
  }
  return groups
}

/** A row the arrow keys land on: a result, or the "show all" row that closes its group. */
export type SearchRow = SearchResult & { kind: string; more?: boolean }

/** Every row in the order the list shows them: what the arrow keys walk and Enter opens. */
export function flatRows(groups: readonly SearchGroup[]): SearchRow[] {
  return groups.flatMap((g) => [
    ...g.results.map((r) => ({ ...r, kind: g.kind })),
    ...(g.more ? [{ title: g.more.label, path: g.more.path, kind: g.kind, more: true }] : []),
  ])
}

/**
 * What the dialog shows for the text in the field. The server's groups count only when its
 * answer is for this very text: an older answer kept while a newer one loads must not be
 * shown, and above all must not be opened. The browser's own groups follow the field at once.
 */
export function searchView(query: string, response: SearchResponse | undefined, extras: readonly SearchGroup[]) {
  const ready = response !== undefined && response.query === query
  return { ready, groups: [...(ready ? response.groups : []), ...extras] }
}

/** What Enter does: open the highlighted row, or wait for the server's answer to this text. */
export function enterAction(ready: boolean, rows: readonly SearchRow[], active: number): { do: "open"; row: SearchRow } | { do: "wait" } | { do: "nothing" } {
  if (!ready) return { do: "wait" }
  const row = rows[active] ?? rows[0]
  return row ? { do: "open", row } : { do: "nothing" }
}

/** Gives focus back to what had it before the dialog opened, if it is still on the page. */
export function restoreFocus(opener: { isConnected: boolean; focus: () => void } | null): void {
  if (opener?.isConnected) opener.focus()
}

/** The index an arrow key moves to, wrapping at both ends. -1 is no row yet. */
export function moveIndex(current: number, delta: 1 | -1, length: number): number {
  if (length <= 0) return -1
  if (current < 0) return delta === 1 ? 0 : length - 1
  return (current + delta + length) % length
}

/** The time range keys a result keeps from the page the search was opened on. */
const keptParams = ["range", "from", "to"]

/** `path` with the current page's time range, unless the path names its own. */
export function keepRange(path: string, currentSearch: string): string {
  const hashAt = path.indexOf("#")
  const hash = hashAt < 0 ? "" : path.slice(hashAt)
  const rest = hashAt < 0 ? path : path.slice(0, hashAt)
  const queryAt = rest.indexOf("?")
  const pathname = queryAt < 0 ? rest : rest.slice(0, queryAt)
  const params = new URLSearchParams(queryAt < 0 ? "" : rest.slice(queryAt + 1))
  const current = new URLSearchParams(currentSearch)
  if (!keptParams.some((k) => params.has(k))) {
    for (const k of keptParams) {
      const v = current.get(k)
      if (v) params.set(k, v)
    }
  }
  const query = params.toString()
  return `${pathname}${query ? `?${query}` : ""}${hash}`
}

/** What a key press asks of the search box. Only the parts of a key event it reads. */
export type KeyLike = {
  key: string
  metaKey: boolean
  ctrlKey: boolean
  altKey: boolean
  shiftKey: boolean
  target: { tagName?: string; isContentEditable?: boolean; getAttribute?: (name: string) => string | null } | null
}

/** Whether focus is somewhere a letter is typed. */
export function inTextField(target: KeyLike["target"]): boolean {
  if (!target) return false
  const tag = (target.tagName ?? "").toUpperCase()
  return (
    tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target.isContentEditable === true || target.getAttribute?.("role") === "textbox"
  )
}

/** ⌘K and Ctrl+K open the search from anywhere; "/" does unless focus is in a text field. */
export function opensSearch(e: KeyLike): boolean {
  if (e.altKey) return false
  if ((e.metaKey || e.ctrlKey) && !e.shiftKey && e.key.toLowerCase() === "k") return true
  return e.key === "/" && !e.metaKey && !e.ctrlKey && !e.shiftKey && !inTextField(e.target)
}

const MAX_RECENTS = 6

/** The part of Storage that recent searches use. */
export type KeyValueStore = Pick<Storage, "getItem" | "setItem" | "removeItem">

/** Recent searches live in this browser, one list per user. */
const recentKey = (username: string) => `flowmon.search.recent.${username}`

/** The browser's storage, or null where it is blocked, private or missing. */
export function browserStorage(): KeyValueStore | null {
  try {
    return globalThis.localStorage ?? null
  } catch {
    return null
  }
}

/** A user's recent searches, newest first. Anything unreadable is no recents. */
export function loadRecents(store: KeyValueStore | null, username: string): string[] {
  try {
    const parsed: unknown = JSON.parse(store?.getItem(recentKey(username)) ?? "[]")
    return Array.isArray(parsed) ? parsed.filter((s): s is string => typeof s === "string" && s !== "").slice(0, MAX_RECENTS) : []
  } catch {
    return []
  }
}

/** `recents` with `query` first and once, at most MAX_RECENTS long. */
export function withRecent(recents: readonly string[], query: string): string[] {
  const text = query.trim()
  if (!text) return [...recents]
  return [text, ...recents.filter((r) => r.toLowerCase() !== text.toLowerCase())].slice(0, MAX_RECENTS)
}

/** Remembers a search that opened something, and returns the list now. Without storage it still returns the list. */
export function rememberRecent(store: KeyValueStore | null, username: string, query: string): string[] {
  const next = withRecent(loadRecents(store, username), query)
  try {
    store?.setItem(recentKey(username), JSON.stringify(next))
  } catch {
    // Storage is full or blocked: the search works, it just isn't remembered.
  }
  return next
}

/** Forgets a user's recent searches, at sign-out: the next person on this browser must not see them. */
export function forgetRecents(store: KeyValueStore | null, username: string): void {
  try {
    store?.removeItem(recentKey(username))
  } catch {
    // Blocked storage has nothing to forget.
  }
}
