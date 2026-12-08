import { describe, expect, it } from "vitest"

import { engineName, engineStores } from "@/lib/stores"

describe("engineStores", () => {
  it("lists the Flow Store, then the Log Store, with the engines the server reports", () => {
    const status = {
      flowStore: { engine: "duckdb", usedBytes: 1, maxBytes: 0, overCap: false },
      logStore: { engine: "clickhouse", usedBytes: 1, maxBytes: 0, overBudget: false },
    }
    expect(engineStores(status)).toEqual([
      { name: "Flow Store", engine: "DuckDB" },
      { name: "Log Store", engine: "ClickHouse" },
    ])
  })

  it("leaves out a store the server doesn't report", () => {
    expect(engineStores(undefined)).toEqual([])
    expect(engineStores({ logStore: { engine: "duckdb", usedBytes: 0, maxBytes: 0, overBudget: false } })).toEqual([
      { name: "Log Store", engine: "DuckDB" },
    ])
  })

  it("shows an engine it doesn't know as reported", () => {
    expect(engineName("timescale")).toBe("timescale")
  })
})
