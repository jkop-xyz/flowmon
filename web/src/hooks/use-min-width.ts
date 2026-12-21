import { useSyncExternalStore } from "react"

/** Tailwind's `sm`: below it a phone gets list rows instead of a table. */
export const SM = 640

/**
 * Whether the viewport is at least `px` wide. Where there is no matchMedia (a test that
 * doesn't stub it), the answer is yes: the wide layout.
 */
export function useMinWidth(px: number): boolean {
  const query = `(min-width: ${px}px)`
  return useSyncExternalStore(
    (onChange) => {
      if (typeof window.matchMedia !== "function") return () => {}
      const m = window.matchMedia(query)
      m.addEventListener("change", onChange)
      return () => m.removeEventListener("change", onChange)
    },
    () => typeof window.matchMedia !== "function" || window.matchMedia(query).matches,
  )
}
