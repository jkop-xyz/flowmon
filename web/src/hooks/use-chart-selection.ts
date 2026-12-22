import { useRef, useState, type KeyboardEvent, type PointerEvent } from "react"

import { dragSelection, keySelection, tapSelection, type Extent, type Selection } from "@/lib/chart-selection"
import { formatWindow } from "@/lib/format"
import { peakSentence, type SeriesPeak, type WindowSelection } from "@/lib/window-selection"

/** Steps either side of a tap, which is less exact than a click. */
const tapAround = 2

/** A touch moving farther than this is a scroll, not a tap. */
const tapSlop = 10

type ChartState = { activeTooltipIndex?: unknown }

/** Recharts' active point as a data index; recharts 3 gives it as a string, such as "12". */
const pointIndex = (state: ChartState) => {
  const i = Number(state.activeTooltipIndex ?? NaN)
  return Number.isInteger(i) && i >= 0 ? i : undefined
}

/**
 * Picking a window on a recharts time chart, which a line chart and a stacked bar chart share: a drag or a
 * click, a tap, the arrow keys, and the live text that says what was picked. `selection` holds the window;
 * this holds only what is in progress (a drag's preview).
 *
 * Spread `chart` onto the recharts chart and `box` onto the element around it, draw `shown` as the
 * highlight, and render `liveText` in a `role="status"` line. With no `extent` (nothing to select) both are
 * undefined.
 *
 * - `times` are the steps' start times, in the order of the chart's data.
 * - `inset` is the px between the chart's edges and its plot, where a tap is placed from its x.
 * - `peaks` and `format` word the live text.
 */
export function useChartSelection({
  extent,
  times,
  inset,
  selection,
  peaks,
  format,
}: {
  extent: Extent | undefined
  times: number[]
  inset: { left: number; right: number }
  selection: WindowSelection
  peaks: SeriesPeak[]
  format: (v: number) => string
}) {
  const kept = selection.selection
  const pick = selection.select
  // A drag in progress: where it began and the window it covers so far.
  const anchor = useRef<number | undefined>(undefined)
  const [preview, setPreview] = useState<Selection>()
  const hover = (state: ChartState) => {
    const i = pointIndex(state)
    return i === undefined ? undefined : times[i]
  }
  const finish = () => {
    if (preview) pick(preview)
    anchor.current = undefined
    setPreview(undefined)
  }
  // Recharts 3 doesn't say which point a touch is on, so a tap is placed from its x across the plot.
  const tapStart = useRef<{ x: number; y: number }>(undefined)
  // A tap that picked a window ends there: the mouse events and the click a browser emulates for it would
  // pick again, and press whatever then lies where the tap was.
  const tapped = useRef(false)

  const chart = extent && {
    onMouseDown: (state: ChartState) => {
      const t = hover(state)
      if (t === undefined) return
      anchor.current = t
      setPreview(dragSelection(t, t, extent))
    },
    onMouseMove: (state: ChartState) => {
      const t = hover(state)
      if (anchor.current !== undefined && t !== undefined) setPreview(dragSelection(anchor.current, t, extent))
    },
    onMouseUp: finish,
    onMouseLeave: finish,
  }

  const onPointerDown = (e: PointerEvent<HTMLElement>) => {
    if (e.pointerType !== "touch") return
    tapStart.current = { x: e.clientX, y: e.clientY }
    tapped.current = false
    // A touch's events all go to where it began, which the redraw after a pick can take out of the page, so
    // its touchend is caught there: from a detached node it wouldn't reach React's listener. Cancelling it
    // stops the browser from emulating mouse events and a click.
    e.target.addEventListener(
      "touchend",
      (end) => {
        if (tapped.current) end.preventDefault()
        tapped.current = false
      },
      { once: true, passive: false },
    )
  }
  const onPointerUp = (e: PointerEvent<HTMLElement>) => {
    const start = tapStart.current
    tapStart.current = undefined
    if (e.pointerType !== "touch" || !extent || !start) return
    if (Math.hypot(e.clientX - start.x, e.clientY - start.y) > tapSlop) return
    const surface = e.currentTarget.querySelector(".recharts-surface")?.getBoundingClientRect()
    if (!surface) return
    const left = surface.left + inset.left
    const right = surface.right - inset.right
    if (e.clientX < left || e.clientX > right) return
    const t = extent.first + ((e.clientX - left) / (right - left)) * (extent.end - extent.first)
    const point = times.findLast((time) => time <= t)
    if (point === undefined) return
    tapped.current = true
    pick(tapSelection(point, extent, tapAround))
  }
  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    if (!extent) return
    if (e.key === "Escape") {
      if (kept) pick(null)
      return
    }
    const next = keySelection(kept ?? null, e.key, e.shiftKey, extent)
    if (!next) return
    e.preventDefault()
    pick(next)
  }

  const box = extent && {
    tabIndex: 0,
    role: "group",
    "aria-label":
      "Chart. Use the left and right arrow keys to select a time window, Shift to extend it, Escape to clear.",
    onKeyDown,
    onPointerDown,
    onPointerUp,
  }
  const liveText =
    kept && !preview
      ? `Selected ${formatWindow(new Date(kept.from), new Date(kept.to))}. ${peakSentence(peaks, format)}. Press Tab for what to do with it.`
      : ""

  return {
    chart,
    box,
    liveText,
    /** The window to highlight: the drag in progress, else the picked one. */
    shown: preview ?? kept,
    /** A drag is in progress. */
    dragging: preview !== undefined,
  }
}
