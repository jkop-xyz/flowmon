import { createContext, useContext, useEffect } from "react"

/**
 * Whether the page has drawn what goes above its rows, so a row the address points at can come
 * into view without the page moving under it. A page whose rows wait on more than their own data
 * says so around them; elsewhere it is true.
 */
export const ArrivalReady = createContext(true)

/**
 * Brings the element with `id` into view with the focus on it (on a row's trigger, the heading
 * that opens it), once the page is ready and on each navigation `key` while `arrived` holds.
 * A frame later, so a row has opened and a closing sheet has let go of the focus.
 */
export function useArrival(id: string | undefined, arrived: boolean, key: string) {
  const ready = useContext(ArrivalReady)
  useEffect(() => {
    if (!id || !arrived || !ready) return
    // Held here: the frame can outlive the page it was set on (a test's teardown removes the global).
    const doc = document
    const frame = requestAnimationFrame(() => {
      const el = doc.getElementById(id)
      const target = el?.querySelector<HTMLElement>('[data-slot="collapsible-trigger"]') ?? el
      target?.focus({ preventScroll: true })
      el?.scrollIntoView?.({ block: "start" })
    })
    return () => cancelAnimationFrame(frame)
  }, [id, arrived, key, ready])
}
