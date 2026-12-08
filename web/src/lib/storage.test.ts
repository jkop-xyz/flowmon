import { describe, expect, it } from "vitest"

import type { StorageEngine } from "@/lib/api"
import { initialValues } from "@/lib/storage"

describe("initialValues", () => {
  it("starts each field at its default and the rest empty", () => {
    const engine: StorageEngine = {
      name: "clickhouse",
      label: "ClickHouse",
      fields: [
        { key: "host", label: "Host", type: "text", required: true },
        { key: "port", label: "Port", type: "number", default: "9000" },
        { key: "password", label: "Password", type: "text", secret: true },
      ],
    }
    expect(initialValues(engine)).toEqual({ host: "", port: "9000", password: "" })
  })
})
