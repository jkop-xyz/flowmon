import { describe, expect, it } from "vitest"

import { engineLabel, engineName, engineStores, moveEta, moveProgress } from "@/lib/stores"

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

describe("engineStores while a store moves", () => {
  it("says the Log Store is moving, and to what", () => {
    const logStore = { engine: "duckdb", usedBytes: 0, maxBytes: 0, overBudget: false, movingTo: "clickhouse" }
    expect(engineStores({ logStore })).toEqual([{ name: "Log Store", engine: "moving to ClickHouse" }])
  })

  it("says the Flow Store is moving, and to what", () => {
    const flowStore = { engine: "duckdb", usedBytes: 0, maxBytes: 0, overCap: false, movingTo: "clickhouse" }
    expect(engineStores({ flowStore })).toEqual([{ name: "Flow Store", engine: "moving to ClickHouse" }])
  })
})

describe("move text", () => {
  it("writes progress and the time left", () => {
    expect(moveProgress({ daysCopied: 12, daysTotal: 30 })).toBe("12 of 30 days copied")
    expect(moveProgress({ daysCopied: 0, daysTotal: 1 })).toBe("0 of 1 day copied")
    expect(moveEta({ phase: "moving", etaSeconds: 90 })).toBe("about 90 s left")
    expect(moveEta({ phase: "moving", etaSeconds: 0.2 })).toBe("almost done")
    expect(moveEta({ phase: "moving" })).toBeNull()
    expect(moveEta({ phase: "paused", etaSeconds: 90 })).toBeNull()
  })

  it("names an engine by its connection", () => {
    const c = [{ id: "ab", name: "Main", engine: "clickhouse", values: {}, secretsSet: [], fromEnv: false }]
    expect(engineLabel("duckdb", c, {})).toBe("DuckDB")
    expect(engineLabel("ab", c, { clickhouse: "ClickHouse" })).toBe("ClickHouse (Main)")
    expect(engineLabel("gone", c, {})).toBe("gone")
  })
})
