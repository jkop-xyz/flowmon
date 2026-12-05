import { describe, expect, it } from "vitest"

import { clampSelection, dragSelection, keySelection, tapSelection, type Extent } from "./chart-selection"

const step = 60_000
// Ten one-minute points, the last one still incomplete.
const e: Extent = { first: 0, end: 10 * step, step, lastComplete: 8 * step }

describe("dragSelection", () => {
  it("covers every dragged point, whichever way it was dragged", () => {
    expect(dragSelection(2 * step, 4 * step, e)).toEqual({ from: 2 * step, to: 5 * step })
    expect(dragSelection(4 * step, 2 * step, e)).toEqual({ from: 2 * step, to: 5 * step })
  })

  it("is one step for a click", () => {
    expect(dragSelection(3 * step, 3 * step, e)).toEqual({ from: 3 * step, to: 4 * step })
  })
})

describe("tapSelection", () => {
  it("takes steps either side, shifting back in at an edge", () => {
    expect(tapSelection(5 * step, e, 2)).toEqual({ from: 3 * step, to: 8 * step })
    expect(tapSelection(0, e, 2)).toEqual({ from: 0, to: 5 * step })
    expect(tapSelection(9 * step, e, 2)).toEqual({ from: 5 * step, to: 10 * step })
  })
})

describe("clampSelection", () => {
  it("never exceeds the data, even when it is shorter than the selection", () => {
    expect(clampSelection({ from: -step, to: 20 * step }, e)).toEqual({ from: 0, to: 10 * step })
  })
})

describe("keySelection", () => {
  it("starts on the last complete step", () => {
    expect(keySelection(null, "ArrowLeft", false, e)).toEqual({ from: 8 * step, to: 9 * step })
    expect(keySelection(null, "ArrowRight", true, e)).toEqual({ from: 8 * step, to: 9 * step })
  })

  it("moves the whole selection and stops at the edges", () => {
    const s = { from: 2 * step, to: 4 * step }
    expect(keySelection(s, "ArrowRight", false, e)).toEqual({ from: 3 * step, to: 5 * step })
    expect(keySelection({ from: 0, to: 2 * step }, "ArrowLeft", false, e)).toEqual({ from: 0, to: 2 * step })
    expect(keySelection({ from: 8 * step, to: 10 * step }, "ArrowRight", false, e)).toEqual({ from: 8 * step, to: 10 * step })
  })

  it("moves only the end with Shift, keeping one step", () => {
    const s = { from: 2 * step, to: 4 * step }
    expect(keySelection(s, "ArrowRight", true, e)).toEqual({ from: 2 * step, to: 5 * step })
    expect(keySelection(s, "ArrowLeft", true, e)).toEqual({ from: 2 * step, to: 3 * step })
    expect(keySelection({ from: 2 * step, to: 3 * step }, "ArrowLeft", true, e)).toEqual({ from: 2 * step, to: 3 * step })
  })

  it("ignores other keys", () => {
    expect(keySelection(null, "a", false, e)).toBeUndefined()
  })
})
