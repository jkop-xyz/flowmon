// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react"
import { useState } from "react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ChoiceHint, ChoiceTitle } from "@/components/page"
import { choiceNaming } from "@/lib/choice"
import { CollapsibleRow } from "@/components/collapsible-row"
import { CountingFields } from "@/components/counting-fields"
import { ClassificationModeField } from "@/components/classification-mode-field"
import { TrafficChart } from "@/components/traffic-chart"
import { UsageChart } from "@/components/usage-chart"
import { Switch } from "@/components/ui/switch"
import { MemoryRouter } from "react-router"

beforeEach(() => {
  // Recharts draws nothing until its container has a size; give it one.
  vi.stubGlobal(
    "ResizeObserver",
    class {
      callback: ResizeObserverCallback
      constructor(callback: ResizeObserverCallback) {
        this.callback = callback
      }
      observe(target: Element) {
        this.callback([{ target, contentRect: { width: 600, height: 300 } } as ResizeObserverEntry], this as unknown as ResizeObserver)
      }
      unobserve() {}
      disconnect() {}
    },
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("a switch or radio with a title and a hint", () => {
  it("is named by the title and described by the hint", () => {
    render(
      <label htmlFor="mp" className="flex">
        <Switch id="mp" {...choiceNaming("mp")} />
        <span>
          <ChoiceTitle id="mp">Observes multiple points</ChoiceTitle>
          <ChoiceHint id="mp">It reports the same packets more than once.</ChoiceHint>
        </span>
      </label>,
    )
    const toggle = screen.getByRole("switch", { name: "Observes multiple points" })
    expect(toggle.getAttribute("aria-describedby")).toBe("mp-hint")
    expect(document.getElementById("mp-hint")?.textContent).toBe("It reports the same packets more than once.")
  })

  it("keeps a Classification Mode radio's name to a few words", () => {
    function Field() {
      const [mode, setMode] = useState<"interface" | "address">("interface")
      return (
        <MemoryRouter>
          <ClassificationModeField value={mode} onChange={setMode} interfaceAvailable idPrefix="m" />
        </MemoryRouter>
      )
    }
    render(<Field />)
    for (const radio of screen.getAllByRole("radio")) {
      const name = radio.getAttribute("aria-labelledby")!.split(" ").map((id) => document.getElementById(id)?.textContent).join(" ")
      expect(name.split(" ").length).toBeLessThanOrEqual(4)
      expect(document.getElementById(radio.getAttribute("aria-describedby")!)?.textContent).toMatch(/Goes wrong/)
    }
    expect(screen.getByRole("radio", { name: "By interface" })).toBeTruthy()
  })
})

describe("the same choice in two open rows", () => {
  const counting = { role: "edge" as const, subnets: [], multiplePoints: false }
  function Rows() {
    return (
      <MemoryRouter>
        {["edge-router", "garage-router"].map((name) => (
          <CollapsibleRow key={name} title={name} attention>
            <CountingFields idPrefix={name} value={counting} subnetsText="" onChange={() => {}} onSubnetsText={() => {}} />
            <ClassificationModeField value="interface" onChange={() => {}} interfaceAvailable idPrefix={name} />
          </CollapsibleRow>
        ))}
      </MemoryRouter>
    )
  }

  it("is told apart by the row's title, first in the name", () => {
    render(<Rows />)
    for (const name of ["edge-router", "garage-router"]) {
      expect(screen.getByRole("switch", { name: `${name} Observes multiple points` })).toBeTruthy()
      expect(screen.getByRole("radio", { name: `${name} By interface` })).toBeTruthy()
    }
    expect(screen.getAllByRole("radiogroup", { name: "Classification" })).toHaveLength(2)
  })
})

describe("a chart", () => {
  const usage = [{ start: 0, end: 3_600_000, inBytes: 1000, outBytes: 500, partial: false }]
  const points = [{ t: "2026-01-01T00:00:00Z", receivedBps: 10, sentBps: 5 }]
  const series = [
    { key: "receivedBps" as const, label: "Received", color: "var(--chart-1)" },
    { key: "sentBps" as const, label: "Sent", color: "var(--chart-2)" },
  ]
  const stops = (root: Element) => [...root.querySelectorAll("[tabindex]")].filter((el) => el.getAttribute("tabindex") !== "-1")

  it("has no Tab stop of Recharts' own", () => {
    const { container } = render(<UsageChart buckets={usage} unit={{ name: "hour", ms: 3_600_000 }} rangeMs={86_400_000} />)
    expect(container.querySelector("svg.recharts-surface")).toBeTruthy()
    expect(stops(container)).toEqual([])
  })

  it("keeps one named Tab stop where it takes arrow keys", () => {
    const { container } = render(
      <MemoryRouter>
        <TrafficChart points={points} series={series} stepSeconds={60} rangeMs={3_600_000} incompleteFrom={0} selectable={{ subject: { kind: "all" } }} />
      </MemoryRouter>,
    )
    expect(container.querySelector("svg.recharts-surface")).toBeTruthy()
    const [only, ...more] = stops(container)
    expect(more).toEqual([])
    expect(only.getAttribute("aria-label")).toMatch(/^Chart\./)
  })
})
