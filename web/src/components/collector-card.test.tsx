// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { CollectorCard } from "@/components/collector-card"
import type { CollectorStatus, PipelineStats } from "@/lib/api"
import { DESKTOP, stubViewport } from "@/test/viewport"

beforeEach(() => {
  stubViewport(DESKTOP)
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function show(stats: Partial<PipelineStats>) {
  const pipeline: PipelineStats = {
    written: 0, dropped: 0, late: 0, future: 0, writeErrors: 0, discarded: 0, noAddresses: 0, optionsRecords: 0, natEvents: 0, queued: 0, queueCapacity: 100, ...stats,
  }
  const status: CollectorStatus = {
    now: "2026-12-01T11:00:00Z",
    listeners: [{ address: "0.0.0.0:2055", datagrams: 10, kernelDrops: 0, dropsCounted: true, requestedBuffer: 1024, grantedBuffer: 1024 } as CollectorStatus["listeners"][number]],
    started: "2026-12-01T10:00:00Z", pipeline, exporters: [],
    droppedOverExporterLimit: 0, maxExporters: 0, droppedOverPendingLimit: 0, maxPending: 0, droppedNewExporterRate: 0,
  }
  render(<CollectorCard status={status} now={Date.parse("2026-12-01T11:00:00Z")} />)
}
const opened = () => screen.getByRole("button", { name: "Details" }).getAttribute("aria-expanded") === "true"

describe("the Collector", () => {
  it.each(["dropped", "discarded", "late", "future"] as const)("opens and counts Flows lost as %s", (why) => {
    show({ [why]: 50 })
    expect(screen.getByText("Dropped 50 Flows")).toBeTruthy()
    expect(opened()).toBe(true)
    expect(screen.queryByText("Nothing lost")).toBeNull()
    expect(screen.queryByText(/Nothing has been lost/)).toBeNull()
  })

  it("stays closed while nothing is lost", () => {
    show({ written: 5000, noAddresses: 3 })
    expect(screen.getByText("Nothing lost")).toBeTruthy()
    expect(opened()).toBe(false)
  })
})
