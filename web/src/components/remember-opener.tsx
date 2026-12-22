import { useLayoutEffect, type RefObject } from "react"

import { returnTarget } from "@/lib/focus-return"

/**
 * Put inside a dialog's or sheet's content: when the content mounts, before focus moves into it,
 * it notes what had focus. Radix gives focus back only to a Trigger, and most of ours open from
 * state, a shortcut or a menu item.
 */
export function RememberOpener({ intoRef }: { intoRef: RefObject<HTMLElement | null> }) {
  useLayoutEffect(() => {
    intoRef.current = returnTarget()
  }, [intoRef])
  return null
}
