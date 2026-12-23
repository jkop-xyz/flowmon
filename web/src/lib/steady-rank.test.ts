import { describe, expect, it } from "vitest"

import { steadyRank } from "@/lib/steady-rank"

const rank = (figures: Record<string, number>, shown: string[], limit = 3) =>
  steadyRank(
    Object.entries(figures).sort((a, b) => b[1] - a[1]),
    ([name]) => name,
    ([, value]) => value,
    shown,
    limit,
  )
    .map(([name]) => name)
    .join("")

describe("steadyRank", () => {
  it("ranks by size at first", () => {
    expect(rank({ a: 10, b: 30, c: 20, d: 5 }, [])).toBe("bca")
  })
  it("keeps two close rows where they were", () => {
    expect(rank({ a: 100, b: 110, c: 20 }, ["a", "b", "c"])).toBe("abc")
  })
  it("moves a row that clearly passed another", () => {
    expect(rank({ a: 100, b: 130, c: 20 }, ["a", "b", "c"])).toBe("bac")
    expect(rank({ a: 100, b: 110, c: 500 }, ["a", "b", "c"])).toBe("cab")
  })
  it("keeps the last row until one that isn't shown clearly passed it", () => {
    expect(rank({ a: 100, b: 50, c: 20, d: 22 }, ["a", "b", "c"])).toBe("abc")
    expect(rank({ a: 100, b: 50, c: 20, d: 26 }, ["a", "b", "c"])).toBe("abd")
  })
  it("drops a row that is gone, and fills its place", () => {
    expect(rank({ a: 100, c: 20, d: 22 }, ["a", "b", "c"])).toBe("acd")
  })
  it("gives the same answer again for the same figures, so a render settles", () => {
    let seed = 7
    const next = () => (seed = (seed * 16807) % 2147483647) / 2147483647
    const names = [..."abcdefgh"]
    let shown: string[] = []
    for (let i = 0; i < 2000; i++) {
      const figures = Object.fromEntries(names.filter(() => next() > 0.2).map((n) => [n, Math.round(next() * 100)]))
      const once = rank(figures, shown, 5)
      expect(rank(figures, [...once], 5)).toBe(once)
      shown = [...once]
    }
  })
})
