import { describe, expect, it } from "vitest"

import { countLabel } from "@/lib/overview"

describe("countLabel", () => {
  it("says a cut-short count as a floor", () => {
    expect(countLabel({ count: 120, approximate: true })).toBe("at least 120")
  })

  it("says none as 0, not at least 0, as the empty Overview did", () => {
    expect(countLabel({ count: 0, approximate: true })).toBe("0")
  })

  it("says an exact count as it is", () => {
    expect(countLabel({ count: 7 })).toBe("7")
  })
})
