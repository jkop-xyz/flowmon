import { Children, isValidElement, useEffect, useLayoutEffect, useRef, useState, type ReactElement, type ReactNode } from "react"

import { EstimateMark } from "@/components/estimate"
import { clockTime, estimateShare, formatBytes } from "@/lib/format"

/** Whether the pointer or keyboard focus is inside the list's card (or the list, outside a card). */
function useInside(list: React.RefObject<HTMLOListElement | null>): boolean {
  const [pointer, setPointer] = useState(false)
  const [focus, setFocus] = useState(false)
  useEffect(() => {
    const el = list.current
    if (!el) return
    const scope = el.closest<HTMLElement>("[data-slot=card]") ?? el
    const enter = () => setPointer(true)
    const leave = () => setPointer(false)
    const focusIn = () => setFocus(true)
    const focusOut = (e: FocusEvent) => setFocus(e.relatedTarget instanceof Node && scope.contains(e.relatedTarget))
    scope.addEventListener("pointerenter", enter)
    scope.addEventListener("pointerleave", leave)
    scope.addEventListener("focusin", focusIn)
    scope.addEventListener("focusout", focusOut)
    return () => {
      scope.removeEventListener("pointerenter", enter)
      scope.removeEventListener("pointerleave", leave)
      scope.removeEventListener("focusin", focusIn)
      scope.removeEventListener("focusout", focusOut)
    }
  }, [list])
  return pointer || focus
}

/**
 * Slides each row from where it was to where it is now (FLIP) when the order changed, so a re-sort
 * reads as movement rather than a swap, and fades in a row that wasn't there. Rows are tracked by
 * their DOM node, which React keeps per key. A row that only moved because one above it grew
 * doesn't slide, and offsetTop leaves out a slide that is still under way.
 */
function useSlide(list: React.RefObject<HTMLOListElement | null>) {
  const tops = useRef(new WeakMap<Element, number>())
  const order = useRef<Element[]>([])
  useLayoutEffect(() => {
    const ol = list.current
    if (!ol) return
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches
    const rows = [...ol.children] as HTMLElement[]
    const was = order.current
    const moved = was.length > 0 && (was.length !== rows.length || was.some((row, i) => row !== rows[i]))
    for (const row of rows) {
      const top = row.offsetTop - ol.offsetTop
      const before = tops.current.get(row)
      if (moved && !reduced && typeof row.animate === "function") {
        if (!was.includes(row)) row.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 300, easing: "ease-out" })
        else if (before !== undefined && Math.abs(before - top) > 1)
          row.animate([{ transform: `translateY(${before - top}px)` }, { transform: "none" }], { duration: 300, easing: "ease-out" })
      }
      tops.current.set(row, top)
    }
    order.current = rows
  })
}

/**
 * A ranked list of BarRows. A refresh that re-sorts it slides the rows to their new places, and
 * while the pointer or focus is in its card the rows keep the order they had (their figures still
 * update), so a row isn't swapped away under the pointer. `updatedAt` adds when the list was
 * refreshed, and says when its order is held.
 */
export function BarList({ children, updatedAt }: { children: ReactNode; updatedAt?: number }) {
  const list = useRef<HTMLOListElement>(null)
  const held = useInside(list)
  const [shownOrder, setShownOrder] = useState<(string | number | null)[]>([])
  const rows = Children.toArray(children).filter((c): c is ReactElement => isValidElement(c))
  const place = new Map(shownOrder.map((key, i) => [key, i]))
  // Stable: rows the list hasn't shown yet keep their new order, after the ones it has.
  const shown = held ? [...rows].sort((a, b) => (place.get(a.key) ?? 1e9) - (place.get(b.key) ?? 1e9)) : rows
  // While nobody holds it, what shows is the new order, remembered for when someone does.
  const keys = rows.map((r) => r.key)
  if (!held && (shownOrder.length !== keys.length || shownOrder.some((k, i) => k !== keys[i]))) setShownOrder(keys)
  useSlide(list)
  return (
    <>
      <ol ref={list} className="flex flex-col gap-3">
        {shown}
      </ol>
      {updatedAt ? (
        <p className="text-xs text-muted-foreground">
          Updated {clockTime(updatedAt, true)}
          {held && " · order held while you're here"}
        </p>
      ) : null}
    </>
  )
}

/**
 * One ranked value: its label and total, over a bar as long as its share of the largest
 * and split into received and sent.
 */
export function BarRow({
  label,
  total,
  received,
  sent,
  max,
  estimated,
  format = formatBytes,
  parts = ["Received", "Sent"],
  colors = ["var(--chart-1)", "var(--chart-2)"],
}: {
  label: ReactNode
  total: number
  received: number
  sent: number
  max: number
  /** The part of total scaled up from sampled Flows. */
  estimated?: number
  /** How the numbers read: bytes by default. */
  format?: (n: number) => string
  /** The names of the bar's two parts, for their tooltips. */
  parts?: [string, string]
  /** The bar's two colours: traffic's blue and orange unless the parts are something else. */
  colors?: [string, string]
}) {
  const width = max > 0 ? Math.max(2, (total / max) * 100) : 0
  return (
    <li className="flex flex-col gap-1">
      <div className="flex items-baseline justify-between gap-2 text-sm">
        <span className="flex min-w-0 items-center gap-2">{label}</span>
        <span className="shrink-0 tabular-nums">
          {estimated ? (
            <EstimateMark title={`${estimateShare(estimated, total)} estimated from sampled packets`} />
          ) : null}
          {estimated ? " " : null}
          {format(total)}
        </span>
      </div>
      <div className="flex h-1.5 overflow-hidden rounded-full bg-muted transition-[width] duration-500 motion-reduce:transition-none" style={{ width: `${width}%` }}>
        <div className="h-full" style={{ flexGrow: received, background: colors[0] }} title={`${parts[0]} ${format(received)}`} />
        <div className="h-full" style={{ flexGrow: sent, background: colors[1] }} title={`${parts[1]} ${format(sent)}`} />
      </div>
    </li>
  )
}
