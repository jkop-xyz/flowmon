import type { Status } from "@/lib/api"

/** How a store engine's short name, as /api/status reports it, is written in the UI. */
const engineNames: Record<string, string> = { duckdb: "DuckDB", clickhouse: "ClickHouse" }

export const engineName = (engine: string) => engineNames[engine] ?? engine

/** The Flow Store and the Log Store with their engines, in the order the footer lists them. */
export function engineStores(status: Status | undefined): { name: string; engine: string }[] {
  const out: { name: string; engine: string }[] = []
  if (status?.flowStore?.engine) out.push({ name: "Flow Store", engine: engineName(status.flowStore.engine) })
  if (status?.logStore?.engine) out.push({ name: "Log Store", engine: engineName(status.logStore.engine) })
  return out
}
