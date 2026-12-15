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

/**
 * How an interface is drawn. A down interface is a problem only when someone described it:
 * an unused port is down all the time. The same rule as the Overview's interface problems
 * (`InterfaceProblem.down`, decided in `internal/httpserver/overview.go`).
 */
export function interfaceTone(i: { up: boolean; alias?: string }): Tone {
  return i.up ? "ok" : i.alias ? "failing" : "idle"
}
