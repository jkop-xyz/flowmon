import { describe, expect, it } from "vitest"

import { niceTicks } from "./format"

describe("niceTicks", () => {
  it("rounds the top up to a clean step above the highest point", () => {
    expect(niceTicks(139e6)).toEqual([0, 50e6, 100e6, 150e6])
  })

  it("ends on the highest point when it is already round", () => {
    expect(niceTicks(1e9)).toEqual([0, 250e6, 500e6, 750e6, 1e9])
    expect(niceTicks(100)).toEqual([0, 25, 50, 75, 100])
  })

  it("steps by 1, 2, 2.5 or 5 times a power of ten", () => {
    expect(niceTicks(7)).toEqual([0, 2, 4, 6, 8])
    expect(niceTicks(0.3)).toEqual([0, 0.1, 0.2, 0.3])
  })

  it("leaves an empty chart to its default axis", () => {
    expect(niceTicks(0)).toEqual([])
  })
})
