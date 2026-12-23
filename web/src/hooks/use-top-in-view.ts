import { useEffect, useState, type RefObject } from "react"

/**
 * Whether the start of a list, which `mark` stands above, hasn't been scrolled past. A list
 * takes new rows at its top only while that is so: later they would push away what is read.
 * Where there is no IntersectionObserver (a test that doesn't stub it), the answer is yes.
 */
export function useTopInView(mark: RefObject<HTMLElement | null>): boolean {
  const [inView, setInView] = useState(true)
  useEffect(() => {
    const el = mark.current
    if (!el || typeof IntersectionObserver === "undefined") return
    const observer = new IntersectionObserver((entries) => {
      const last = entries[entries.length - 1]
      // Below the window is not past it yet.
      setInView(last.isIntersecting || last.boundingClientRect.top > 0)
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [mark])
  return inView
}
