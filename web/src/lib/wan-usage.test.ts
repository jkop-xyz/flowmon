import { describe, expect, it } from "vitest"

import { lineLimits } from "./wan-usage"

const gbit = 1e9
const mbit = 1e6

describe("lineLimits", () => {
  it("leaves the line off when the traffic stays far below it, so the axis fits the traffic", () => {
    expect(lineLimits(gbit, gbit, 139 * mbit)).toEqual([])
  })

  it("draws the line once the traffic reaches a third of it", () => {
    expect(lineLimits(gbit, gbit, 400 * mbit)).toEqual([{ value: gbit, label: "Line 1.00 Gbit/s" }])
  })

  it("draws the line on an empty chart, which has no traffic to fit", () => {
    expect(lineLimits(gbit, gbit, 0)).toHaveLength(1)
  })

  it("keeps only the direction the traffic comes near on an asymmetric line", () => {
    expect(lineLimits(gbit, 100 * mbit, 90 * mbit)).toEqual([{ value: 100 * mbit, label: "Line up 100 Mbit/s" }])
  })

  it("puts the lower label below its line when both directions show", () => {
    expect(lineLimits(500 * mbit, 400 * mbit, 300 * mbit)).toEqual([
      { value: 500 * mbit, label: "Line down 500 Mbit/s" },
      { value: 400 * mbit, label: "Line up 400 Mbit/s", side: "below" },
    ])
  })
})
