import { describe, expect, it } from "vitest"

import { chartFlowShare, flowShare, hasPeakMinutes, lineLimits, peakRate, windowCoverage } from "./wan-usage"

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

describe("windowCoverage", () => {
  const point = (minute: number, inBps: number, flowInBps?: number) => ({
    t: new Date(Date.UTC(2026, 11, 5, 9, minute)).toISOString(),
    inBps,
    outBps: inBps / 10,
    inBytes: 0,
    outBytes: 0,
    flowInBps,
    flowOutBps: flowInBps === undefined ? undefined : flowInBps / 10,
  })
  const wan = { points: [point(0, 100), point(1, 200, 100), point(2, 400, 200), point(3, 800, 800)] }
  const at = (m: number) => Date.UTC(2026, 11, 5, 9, m)

  it("averages the steps that start inside the window", () => {
    expect(windowCoverage(wan, at(1), at(3))).toEqual({ downBps: 300, upBps: 30, flowDownBps: 150, flowUpBps: 15 })
  })

  it("counts a missing Flow figure as nothing, and an empty window as zero", () => {
    expect(windowCoverage(wan, at(0), at(1)).flowDownBps).toBe(0)
    expect(windowCoverage(wan, at(10), at(11)).downBps).toBe(0)
  })

  it("gives the Flows share of both directions, or none without traffic", () => {
    expect(flowShare(windowCoverage(wan, at(1), at(3)))).toBeCloseTo(0.5)
    expect(flowShare(windowCoverage(wan, at(10), at(11)))).toBeUndefined()
  })
})

describe("chartFlowShare", () => {
  const point = (minute: number, bps: number, flowBps: number) => ({
    t: new Date(Date.UTC(2026, 11, 5, 9, minute)).toISOString(),
    inBps: bps,
    outBps: 0,
    inBytes: 0,
    outBytes: 0,
    flowInBps: flowBps,
    flowOutBps: 0,
  })
  // Flows of the last two minutes are still arriving.
  const wan = {
    points: [point(0, 100, 90), point(1, 100, 70), point(2, 100, 10), point(3, 100, 0)],
    flows: true,
    flowsIncompleteFrom: new Date(Date.UTC(2026, 11, 5, 9, 2, 30)).toISOString(),
    stepSeconds: 60,
  }

  it("leaves out the steps that Flows may still arrive for", () => {
    expect(chartFlowShare(wan)).toBeCloseTo(0.8)
  })

  it("is unknown without Flows, and when every step is still filling", () => {
    expect(chartFlowShare({ ...wan, flows: false })).toBeUndefined()
    expect(chartFlowShare({ ...wan, points: wan.points.slice(2) })).toBeUndefined()
  })
})

describe("peakRate", () => {
  const avg = { inBps: 59 * mbit, outBps: 5 * mbit }
  it("prefers the busiest minute over the step's average", () => {
    const points = [avg, { ...avg, peakInBps: 220 * mbit, peakOutBps: 9 * mbit }]
    expect(peakRate(points, "in")).toBe(220 * mbit)
    expect(peakRate(points, "out")).toBe(9 * mbit)
    expect(hasPeakMinutes(points)).toBe(true)
  })
  it("falls back to the averages when no point has a busiest minute", () => {
    expect(peakRate([avg], "in")).toBe(59 * mbit)
    expect(hasPeakMinutes([avg])).toBe(false)
    expect(peakRate([], "out")).toBe(0)
  })
  it("lets a busy minute bring the line's speed onto the chart", () => {
    const points = [{ ...avg, peakInBps: 400 * mbit, peakOutBps: 9 * mbit }]
    expect(lineLimits(gbit, gbit, peakRate(points, "in"))).toHaveLength(1)
    expect(lineLimits(gbit, gbit, Math.max(avg.inBps, avg.outBps))).toEqual([])
  })
})
