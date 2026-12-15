import { describe, expect, it } from "vitest"

import { interfaceTone } from "@/lib/status"

describe("interfaceTone", () => {
  it("draws an interface that is up as ok", () => {
    expect(interfaceTone({ up: true })).toBe("ok")
    expect(interfaceTone({ up: true, alias: "Uplink" })).toBe("ok")
  })

  it("draws a down interface with a description as failing", () => {
    expect(interfaceTone({ up: false, alias: "Uplink" })).toBe("failing")
  })

  it("draws a down interface nobody described as idle: an unused port", () => {
    expect(interfaceTone({ up: false })).toBe("idle")
    expect(interfaceTone({ up: false, alias: "" })).toBe("idle")
  })
})
