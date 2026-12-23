import { useEffect, useState } from "react"

/**
 * `atTop`: whether the start of a list, which the element with the ref `mark` stands above, hasn't
 * been scrolled past. A list takes new rows at its top only while that is so: later they would
 * push away what is read. Without such an element, or an IntersectionObserver (a test that
 * doesn't stub it), the answer is yes.
 */
export function useTopInView() {
  // A state and not a ref object, so that an element that comes back is watched again.
  const [el, setEl] = useState<HTMLElement | null>(null)
  const [seen, setSeen] = useState<{ el: HTMLElement; inView: boolean }>()
  useEffect(() => {
    if (!el || typeof IntersectionObserver === "undefined") return
    const observer = new IntersectionObserver((entries) => {
      const last = entries[entries.length - 1]
      // Below the window is not past it yet.
      setSeen({ el, inView: last.isIntersecting || last.boundingClientRect.top > 0 })
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [el])
  return { atTop: seen && seen.el === el ? seen.inView : true, mark: setEl, showTop: () => el?.scrollIntoView({ block: "center" }) }
}
