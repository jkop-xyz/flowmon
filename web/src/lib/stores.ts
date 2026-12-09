import type { Status, StorageConnection, StoreMove } from "@/lib/api"
import { formatSeconds } from "@/lib/format"

/** How a store engine's short name, as /api/status reports it, is written in the UI. */
const engineNames: Record<string, string> = { duckdb: "DuckDB", clickhouse: "ClickHouse" }

export const engineName = (engine: string) => engineNames[engine] ?? engine

/** The Flow Store and the Log Store with their engines, in the order the footer lists them. */
export function engineStores(status: Status | undefined): { name: string; engine: string }[] {
  const out: { name: string; engine: string }[] = []
  if (status?.flowStore?.engine) out.push({ name: "Flow Store", engine: engineName(status.flowStore.engine) })
  if (status?.logStore?.engine) {
    const ls = status.logStore
    out.push({ name: "Log Store", engine: ls.movingTo ? `moving to ${engineName(ls.movingTo)}` : engineName(ls.engine) })
  }
  return out
}

/** The built-in engine's id in a move, which no connection has. */
export const builtinEngine = "duckdb"

/** A move's engine id in words: "DuckDB", or the connection's name and engine. */
export function engineLabel(id: string, connections: StorageConnection[], engineLabels: Record<string, string>): string {
  if (id === builtinEngine) return engineName(builtinEngine)
  const c = connections.find((x) => x.id === id)
  return c ? `${engineLabels[c.engine] ?? c.engine} (${c.name})` : id
}

/** "12 of 30 days copied", with the records when a day is only part of the work. */
export function moveProgress(m: Pick<StoreMove, "daysCopied" | "daysTotal">): string {
  return `${m.daysCopied} of ${m.daysTotal} ${m.daysTotal === 1 ? "day" : "days"} copied`
}

/** How long the rest of the copy is expected to take, or null before a day has been copied. */
export function moveEta(m: Pick<StoreMove, "etaSeconds" | "phase">): string | null {
  if (m.phase !== "moving" || m.etaSeconds === undefined) return null
  return m.etaSeconds < 1 ? "almost done" : `about ${formatSeconds(m.etaSeconds)} left`
}
