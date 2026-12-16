import { Tabs } from "radix-ui"
import { useCallback, useEffect, type ReactNode } from "react"
import { useLocation, useNavigate, useSearchParams } from "react-router"

import { selectedTab, tabParam } from "@/lib/tabs"
import { cn } from "@/lib/utils"

/**
 * One section of a detail page, as a tab. `count` follows the label after a dot ("DNS · 44 blocked",
 * "Log lines · 0"); leave it out where a count says nothing (Activity). `hashes` are the anchors that
 * used to scroll to this section before it was a tab, so an old link still opens it.
 */
export type DetailTab = {
  id: string
  label: string
  count?: ReactNode
  hashes?: string[]
  content: ReactNode
}

/**
 * A detail page's sections as tabs, so an empty one costs a "· 0" in the bar and no space below it.
 * The selected tab lives in the URL (replacing the entry, so Back leaves the page rather than
 * stepping through tabs), and an old `#hash` is turned into its `?tab=`. Radix gives the roles,
 * the arrow keys and focus that stays on the tab. On a phone the bar scrolls sideways.
 */
export function DetailTabs({ tabs, label }: { tabs: DetailTab[]; label: string }) {
  const [search] = useSearchParams()
  const { pathname, hash } = useLocation()
  const navigate = useNavigate()
  const value = selectedTab(tabs, search, hash)
  const select = useCallback(
    (id: string) => {
      const next = new URLSearchParams(search)
      next.set(tabParam, id)
      void navigate({ pathname, search: `?${next}` }, { replace: true })
    },
    [navigate, pathname, search],
  )
  // An old anchor becomes the tab it named, so the address shows what is open.
  const anchor = hash.replace(/^#/, "")
  const legacy = anchor !== "" && !search.has(tabParam) && tabs.some((t) => t.id === anchor || t.hashes?.includes(anchor))
  useEffect(() => {
    if (legacy && value) select(value)
  }, [legacy, value, select])

  return (
    <Tabs.Root value={value} onValueChange={select} className="flex min-w-0 flex-col gap-4">
      <Tabs.List
        aria-label={label}
        className="-mx-1 flex min-w-0 gap-1 overflow-x-auto border-b px-1 [scrollbar-width:thin]"
      >
        {tabs.map((t) => (
          <Tabs.Trigger
            key={t.id}
            value={t.id}
            className={cn(
              "-mb-px shrink-0 border-b-2 border-transparent px-2 py-2 text-sm whitespace-nowrap text-muted-foreground outline-none",
              "hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50",
              "data-[state=active]:border-primary data-[state=active]:font-medium data-[state=active]:text-foreground",
            )}
          >
            {t.label}
            {t.count !== undefined && <span className="tabular-nums"> · {t.count}</span>}
          </Tabs.Trigger>
        ))}
      </Tabs.List>
      {tabs.map((t) => (
        <Tabs.Content key={t.id} value={t.id} className="flex min-w-0 flex-col gap-6 outline-none">
          {t.content}
        </Tabs.Content>
      ))}
    </Tabs.Root>
  )
}
