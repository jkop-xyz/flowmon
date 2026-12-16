import type { DetailTab } from "@/components/detail-tabs"

/** The URL key of the selected tab: `?tab=talked-to`. */
export const tabParam = "tab"

/** The tab an address opens: `?tab=`, else a tab an old `#hash` named, else the first. */
export function selectedTab(tabs: Pick<DetailTab, "id" | "hashes">[], search: URLSearchParams, hash: string) {
  const asked = search.get(tabParam)
  const byParam = tabs.find((t) => t.id === asked)
  if (byParam) return byParam.id
  const anchor = hash.replace(/^#/, "")
  return (anchor && tabs.find((t) => t.id === anchor || t.hashes?.includes(anchor))?.id) || tabs[0]?.id
}
