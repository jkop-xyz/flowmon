import type { SourceHealth } from "@/lib/api"

/** How a state is drawn: the dot, and the colour of its words. Only a state, never an action or an area. */
export type Tone = "ok" | "warning" | "failing" | "idle"

/**
 * The words for how something is doing, the same on Sources, Overview, Devices and in Rule messages.
 * A page picks a name and reads word and tone from here; it never writes its own.
 */
export const statusWords = {
  healthy: { tone: "ok", word: "Healthy" },
  failing: { tone: "failing", word: "Failing" },
  waiting: { tone: "idle", word: "Waiting" },
  silent: { tone: "idle", word: "Silent" },
  off: { tone: "idle", word: "Off" },
} as const satisfies Record<string, { tone: Tone; word: string }>

export type StatusName = keyof typeof statusWords

/** Which word a Data Source's health state takes. */
export const sourceStatus = {
  ok: "healthy",
  failing: "failing",
  starting: "waiting",
  disabled: "off",
} as const satisfies Record<SourceHealth["state"], StatusName>
