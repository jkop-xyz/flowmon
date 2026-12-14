import { describe, expect, it } from "vitest"

import { macMatches } from "@/lib/devices"

describe("macMatches", () => {
  const mac = "02:00:5e:10:00:01"
  it("finds a piece of a MAC in any notation, with or without separators", () => {
    for (const needle of ["5e:10", "5e-10", "5e10", "02005e", "0200.5e10", "10:00:01"]) expect(macMatches(mac, needle)).toBe(true)
  })
  it("doesn't match a short or unrelated piece", () => {
    expect(macMatches(mac, "5e1")).toBe(true)
    expect(macMatches(mac, "ab")).toBe(false)
    expect(macMatches(mac, "kitchen")).toBe(false)
    expect(macMatches(undefined, "5e10")).toBe(false)
    expect(macMatches(mac, "")).toBe(false)
  })
})
