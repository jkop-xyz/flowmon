/** A window picked on a chart, in ms: `from` is a step's start and `to` the end of the last step covered. */
export type Selection = { from: number; to: number }

/** What a chart can select: whole steps from `first` to `end`, and the latest step whose data is complete. */
export type Extent = { first: number; end: number; step: number; lastComplete: number }

/** Keeps a selection of at least one step inside the extent, shifting it back in before cutting it short. */
export function clampSelection(s: Selection, e: Extent): Selection {
  const length = Math.min(Math.max(s.to - s.from, e.step), e.end - e.first)
  const from = Math.min(Math.max(s.from, e.first), e.end - length)
  return { from, to: from + length }
}

/** The whole steps covering two dragged points, given by their start times in either order. */
export function dragSelection(a: number, b: number, e: Extent): Selection {
  return clampSelection({ from: Math.min(a, b), to: Math.max(a, b) + e.step }, e)
}

/** The step at `t`, and `around` steps either side of it: a click, or a tap with a fat finger. */
export function tapSelection(t: number, e: Extent, around = 0): Selection {
  return clampSelection({ from: t - around * e.step, to: t + (around + 1) * e.step }, e)
}

/**
 * What an arrow key does to the selection: Left/Right move it a step, with Shift they move its end,
 * and with none they select the last complete step. Other keys change nothing (undefined).
 */
export function keySelection(current: Selection | null, key: string, shift: boolean, e: Extent): Selection | undefined {
  if (key !== "ArrowLeft" && key !== "ArrowRight") return undefined
  const dir = key === "ArrowLeft" ? -1 : 1
  if (!current) return tapSelection(e.lastComplete, e)
  const d = dir * e.step
  if (shift) {
    // The end moves, but a selection always keeps one step.
    return clampSelection({ from: current.from, to: Math.max(current.to + d, current.from + e.step) }, e)
  }
  return clampSelection({ from: current.from + d, to: current.to + d }, e)
}
