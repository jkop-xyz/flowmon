import type { DetailTab } from "@/components/detail-tabs"

/** The URL key of the selected tab: `?tab=talked-to`. */
export const tabParam = "tab"

/** The URL key of how Talked to is grouped: `?by=service`. */
export const byParam = "by"

/**
 * The page's query string without what only this page reads (its tab, how Talked to is grouped), for
 * a link to another page. Its time range and Exporter go on.
 */
export function pivotSearch(search: string): string {
  const params = new URLSearchParams(search)
  params.delete(tabParam)
  params.delete(byParam)
  const text = params.toString()
  return text ? `?${text}` : ""
}

/** The tab an address opens: `?tab=`, else the tab a `#hash` names, else the first. */
export function selectedTab(tabs: Pick<DetailTab, "id">[], search: URLSearchParams, hash: string) {
  const asked = search.get(tabParam)
  const byParam = tabs.find((t) => t.id === asked)
  if (byParam) return byParam.id
  const anchor = hash.replace(/^#/, "")
  return (anchor && tabs.find((t) => t.id === anchor)?.id) || tabs[0]?.id
}
