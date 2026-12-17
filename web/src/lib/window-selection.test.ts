import { describe, expect, it } from "vitest"

import { peakSentence, plotPlacement, windowPeaks } from "./window-selection"

const step = 60_000
const points = [0, 1, 2, 3, 4].map((i) => ({ time: i * step, down: [5, 9, 40, 12, 7][i]!, up: [1, 1, 2, 1, 1][i]! }))
const series = [
  { key: "down" as const, label: "Download" },
  { key: "up" as const, label: "Upload" },
]

describe("windowPeaks", () => {
  it("takes each series' highest point among the steps inside the window", () => {
    expect(windowPeaks(points, series, { from: step, to: 4 * step })).toEqual([
      { label: "Download", value: 40 },
      { label: "Upload", value: 2 },
    ])
  })

  it("leaves out the step that starts at the window's end", () => {
    expect(windowPeaks(points, series, { from: 0, to: 2 * step })[0]!.value).toBe(9)
  })
})

describe("peakSentence", () => {
  it("lists the series that had anything", () => {
    expect(
      peakSentence(
        [
          { label: "Download", value: 40 },
          { label: "Upload", value: 0 },
        ],
        (v) => `${v} Mbit/s`,
      ),
    ).toBe("Peak Download 40 Mbit/s")
  })

  it("says so when nothing happened", () => {
    expect(peakSentence([{ label: "Download", value: 0 }], String)).toBe("Nothing in this window")
  })
})

describe("plotPlacement", () => {
  it("keeps the popover inside the chart", () => {
    expect(plotPlacement(0.5, 96, 8)).toMatchObject({ "--popover-left": expect.stringContaining("clamp(0px") })
  })
})
