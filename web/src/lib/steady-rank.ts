import { useState } from "react"

/** How much more a row must have than the one above it to pass it. */
export const passMargin = 0.25

/**
 * The `limit` largest rows, in the order they had in `shown` unless one clearly passed another: figures over a few
 * minutes that slide along trade places at almost every refresh when they are close, and the list never rests.
 * The same goes for a row that isn't shown: it takes the place of one that it clearly passed. `rows` come largest first.
 */
export function steadyRank<T>(rows: T[], keyOf: (row: T) => string, valueOf: (row: T) => number, shown: string[], limit: number): T[] {
  const place = new Map(shown.map((key, i) => [key, i]))
  const at = (row: T) => place.get(keyOf(row)) ?? shown.length
  const out: T[] = []
  for (const row of [...rows].sort((a, b) => at(a) - at(b))) {
    const passed = out.findIndex((above) => valueOf(row) > valueOf(above) * (1 + passMargin))
    out.splice(passed < 0 ? out.length : passed, 0, row)
  }
  return out.slice(0, limit)
}

/** `steadyRank` against what this component showed last. */
export function useSteadyRank<T>(rows: T[], keyOf: (row: T) => string, valueOf: (row: T) => number, limit: number): T[] {
  const [shown, setShown] = useState<string[]>([])
  const ranked = steadyRank(rows, keyOf, valueOf, shown, limit)
  const keys = ranked.map(keyOf)
  if (keys.length !== shown.length || keys.some((key, i) => key !== shown[i])) setShown(keys)
  return ranked
}
