import type { LogLine } from "@/lib/logs"

/**
 * Live tail is in one of three states, never a mix of flags:
 * - off: nothing streams.
 * - live: new lines go to the top of `lines`, newest first.
 * - paused: the reader scrolled away from the top. `lines` stays as it was, so the page
 *   doesn't move, and new lines wait in `pending` for the "N new lines" pill.
 */
export type Tail =
  | { mode: "off" }
  | { mode: "live"; lines: LogLine[] }
  | { mode: "paused"; lines: LogLine[]; pending: LogLine[] }

export type TailEvent =
  | { type: "start" }
  | { type: "stop" }
  /** The filters changed: what was shown no longer matches. */
  | { type: "restart" }
  | { type: "pause" }
  | { type: "resume" }
  /** A batch in arrival order, oldest first, as the stream sends it. */
  | { type: "lines"; lines: LogLine[] }

/** The most lines Live tail keeps, so a busy log doesn't grow the page for ever. */
export const tailKeep = 1000

/** How long to wait before the stream is opened again, after so many tries: 1 s, doubling up to a minute. */
export const reopenDelay = (tries: number) => Math.min(1000 * 2 ** tries, 60_000)

export const tailOff: Tail = { mode: "off" }

const newestFirst = (batch: LogLine[]) => batch.slice().reverse()

export function tailReducer(state: Tail, event: TailEvent): Tail {
  switch (event.type) {
    case "start":
      return state.mode === "off" ? { mode: "live", lines: [] } : state
    case "stop":
      return tailOff
    case "restart":
      return state.mode === "off" ? state : { mode: "live", lines: [] }
    case "pause":
      return state.mode === "live" ? { mode: "paused", lines: state.lines, pending: [] } : state
    case "resume":
      return state.mode === "paused" ? { mode: "live", lines: [...state.pending, ...state.lines].slice(0, tailKeep) } : state
    case "lines":
      if (state.mode === "live") return { mode: "live", lines: [...newestFirst(event.lines), ...state.lines].slice(0, tailKeep) }
      if (state.mode === "paused") return { ...state, pending: [...newestFirst(event.lines), ...state.pending].slice(0, tailKeep) }
      return state
  }
}

/** How many lines wait behind the pill. */
export function pendingCount(state: Tail): number {
  return state.mode === "paused" ? state.pending.length : 0
}
