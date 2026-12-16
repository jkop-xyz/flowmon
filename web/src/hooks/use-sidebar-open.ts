import { useCallback, useState, useSyncExternalStore } from "react"

import { sidebarOpen, storedSidebarChoice, storeSidebarChoice, wideQuery } from "@/lib/sidebar-preference"

const subscribe = (notify: () => void) => {
  const mql = window.matchMedia(wideQuery)
  mql.addEventListener("change", notify)
  return () => mql.removeEventListener("change", notify)
}

/**
 * The sidebar's open state for the SidebarProvider: the person's stored choice wins; without one
 * it follows the window, so a narrow window starts as the icon rail.
 */
export function useSidebarOpen() {
  const wide = useSyncExternalStore(subscribe, () => window.matchMedia(wideQuery).matches)
  const [choice, setChoice] = useState(storedSidebarChoice)
  const onOpenChange = useCallback((open: boolean) => {
    setChoice(open)
    storeSidebarChoice(open)
  }, [])
  return { open: sidebarOpen(choice, wide), onOpenChange }
}
