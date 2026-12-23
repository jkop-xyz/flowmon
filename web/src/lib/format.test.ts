import { describe, expect, it } from "vitest"

import { countedNote, formatBitsAxis, niceTicks } from "./format"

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

describe("formatBitsAxis", () => {
  it("drops a fraction of zeros, and only that", () => {
    expect(formatBitsAxis(1e9)).toBe("1 Gbit/s")
    expect(formatBitsAxis(150e6)).toBe("150 Mbit/s")
    expect(formatBitsAxis(2.5e9)).toBe("2.50 Gbit/s")
    expect(formatBitsAxis(0)).toBe("0 bit/s")
  })
})

describe("countedNote", () => {
  const from = "2026-11-18T10:00:00Z"
  const to = "2026-11-18T12:00:00Z"
  const times = `from ${new Date(from).toLocaleString()} to ${new Date(to).toLocaleString()}.`
  it("names the whole hours or days a list's answer counts", () => {
    expect(countedNote({ source: "hour", from, to })).toBe(`Counts whole hours, ${times}`)
    expect(countedNote({ source: "day", from, to })).toBe(`Counts whole days (UTC), ${times}`)
  })
})
