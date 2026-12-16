import { describe, expect, it } from "vitest"

import { sidebarOpen, storedSidebarChoice } from "@/lib/sidebar-preference"

const stored = (value: string | null) => ({ getItem: () => value })

describe("sidebar preference", () => {
  it("follows the window until the person chooses", () => {
    expect(sidebarOpen(null, true)).toBe(true)
    expect(sidebarOpen(null, false)).toBe(false)
  })

  it("lets a stored choice win over the window, either way", () => {
    expect(sidebarOpen(true, false)).toBe(true)
    expect(sidebarOpen(false, true)).toBe(false)
  })

  it("reads only a stored true or false as a choice", () => {
    expect(storedSidebarChoice(stored("true"))).toBe(true)
    expect(storedSidebarChoice(stored("false"))).toBe(false)
    expect(storedSidebarChoice(stored(null))).toBeNull()
    expect(storedSidebarChoice(stored("yes"))).toBeNull()
    expect(storedSidebarChoice({ getItem: () => { throw new Error("denied") } })).toBeNull()
  })
})
