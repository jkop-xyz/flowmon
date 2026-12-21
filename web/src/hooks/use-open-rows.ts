import { useState, type ReactNode } from "react"

import type { ListRowOpens } from "@/components/responsive-table"

/**
 * Rows that open in place, for a list whose rows have actions of their own: `opens(key, panel)`
 * gives a row its disclosure, and `panel` (outside the row's stretched button) holds the buttons.
 */
export function useOpenRows() {
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set())
  const toggle = (key: string) =>
    setOpen((s) => {
      const next = new Set(s)
      if (!next.delete(key)) next.add(key)
      return next
    })
  // No panel (`false`, say, for a user without the actions) leaves the row closed for good.
  return (key: string, panel: ReactNode): ListRowOpens =>
    panel === false || panel == null ? {} : { onOpen: () => toggle(key), expanded: open.has(key), panel }
}
