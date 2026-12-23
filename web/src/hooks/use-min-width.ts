import { useSyncExternalStore } from "react"

/** Tailwind's `sm`: below it a phone gets list rows instead of a table. */
export const SM = 640

/** Tailwind's `md`: below it the sidebar is a sheet, and a log line hides its app or unit. */
export const MD = 768

/** Tailwind's `lg`: below it a table with many columns gets list rows too, as a narrow or zoomed window. */
export const LG = 1024

/** Tailwind's `xl`: from it a log line shows its Data Source beside its host. */
export const XL = 1280

/** Tailwind's `2xl`: from it a log line shows its Device too. */
export const XXL = 1536

/**
 * Whether the viewport is at least `px` wide. Where there is no matchMedia (a test that
 * doesn't stub it), the answer is yes: the wide layout.
 */
export function useMinWidth(px: number): boolean {
  const { subscribe, snapshot } = store(px)
  return useSyncExternalStore(subscribe, snapshot)
}

type Store = { subscribe: (onChange: () => void) => () => void; snapshot: () => boolean }
const stores = new Map<number, Store>()

/** The same functions every render, so React subscribes once per mount, not once per render. */
function store(px: number): Store {
  let s = stores.get(px)
  if (!s) {
    const query = `(min-width: ${px}px)`
    s = {
      subscribe: (onChange) => {
        if (typeof window.matchMedia !== "function") return () => {}
        const m = window.matchMedia(query)
        m.addEventListener("change", onChange)
        return () => m.removeEventListener("change", onChange)
      },
      snapshot: () => typeof window.matchMedia !== "function" || window.matchMedia(query).matches,
    }
    stores.set(px, s)
  }
  return s
}
