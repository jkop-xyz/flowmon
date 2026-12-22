import { describe, expect, it } from "vitest"

import {
  defaultLayout,
  defaultOrder,
  isDefault,
  offByDefault,
  moveSection,
  resolveLayout,
  setHidden,
  type SavedSection,
} from "./overview-layout"

const ids = (saved: SavedSection[] | null) => resolveLayout(saved).map((e) => e.id)
const shown = (...list: string[]): SavedSection[] => list.map((id) => ({ id, hidden: false }))

describe("resolveLayout", () => {
  it("gives the default order for null, with the optional cards off", () => {
    expect(resolveLayout(null)).toEqual(defaultOrder.map((id) => ({ id, hidden: offByDefault.has(id) })))
  })

  it("keeps the saved order and hidden flags", () => {
    const saved = [...shown("health", "routeros", "top", "figures", "load", "dns"), { id: "internet", hidden: true }]
    expect(resolveLayout(saved)).toEqual(saved)
  })

  it("drops unknown ids", () => {
    expect(ids(shown("future", "load", "figures", "dns", "top", "internet", "health"))).toEqual([
      "load",
      "figures",
      "dns",
      "top",
      "internet",
      "health",
      "routeros",
    ])
  })

  it("inserts a missing section after its default predecessor, shown", () => {
    const saved = [{ id: "health", hidden: true }, ...shown("top", "figures", "load", "internet")]
    const out = resolveLayout(saved)
    expect(out.map((e) => e.id)).toEqual(["health", "routeros", "top", "figures", "load", "dns", "internet"])
    expect(out.find((e) => e.id === "dns")?.hidden).toBe(false)
  })

  it("inserts a missing first section at the front", () => {
    expect(ids(shown("load", "dns", "top", "internet", "health"))).toEqual([
      "figures",
      "load",
      "dns",
      "top",
      "internet",
      "health",
      "routeros",
    ])
  })

  it("chains several missing sections off the nearest one present", () => {
    expect(ids(shown("health", "figures"))).toEqual(["health", "routeros", "figures", "load", "dns", "top", "internet"])
  })

  it("keeps the first of a duplicated id", () => {
    const saved = [{ id: "top", hidden: true }, ...shown("figures", "load", "dns", "top")]
    const out = resolveLayout(saved)
    expect(out.filter((e) => e.id === "top")).toEqual([{ id: "top", hidden: true }])
    expect(out).toHaveLength(defaultOrder.length)
  })

  it("gives the default order, shown, for an empty save", () => {
    expect(resolveLayout([])).toEqual(resolveLayout(null))
  })
})

describe("editing", () => {
  const order = (layout: { id: string }[]) => layout.map((e) => e.id)

  it("moves a section to a new place and leaves the input alone", () => {
    const before = defaultLayout()
    expect(order(moveSection(before, 0, 2))).toEqual(["load", "dns", "figures", "top", "internet", "health", "routeros"])
    expect(order(moveSection(before, 5, 4))).toEqual(["figures", "load", "dns", "top", "health", "internet", "routeros"])
    expect(order(before)).toEqual(defaultOrder)
  })

  it("ignores a move out of range", () => {
    const before = defaultLayout()
    expect(moveSection(before, 0, -1)).toBe(before)
    expect(moveSection(before, 6, 7)).toBe(before)
  })

  it("hides and shows one section", () => {
    const hidden = setHidden(defaultLayout(), "dns", true)
    expect(hidden.find((e) => e.id === "dns")?.hidden).toBe(true)
    expect(hidden.filter((e) => e.hidden)).toHaveLength(offByDefault.size + 1)
    expect(setHidden(hidden, "dns", false)).toEqual(defaultLayout())
  })

  it("draws a layout saved before the optional cards as saved: every card it showed stays shown", () => {
    const saved = shown(...defaultOrder)
    expect(resolveLayout(saved)).toEqual(saved)
    const reordered = [{ id: "internet", hidden: false }, ...shown("figures", "load", "dns", "top", "health", "routeros")]
    expect(resolveLayout(reordered)).toEqual(reordered)
  })

  it("still shows a section a saved layout lacks, as before", () => {
    const out = resolveLayout([{ id: "figures", hidden: true }])
    expect(out[0]).toEqual({ id: "figures", hidden: true })
    expect(out.find((e) => e.id === "internet")?.hidden).toBe(false)
  })

  it("knows the default only when order and visibility both match", () => {
    expect(isDefault(defaultLayout())).toBe(true)
    expect(isDefault(moveSection(defaultLayout(), 0, 1))).toBe(false)
    expect(isDefault(setHidden(defaultLayout(), "top", true))).toBe(false)
  })
})
