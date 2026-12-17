// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { WANLoadCard } from "@/components/wan-load-card"
import type { WANLoad } from "@/lib/api"

const step = 60_000
const start = Date.UTC(2026, 11, 17, 16, 0, 0)
const wan: WANLoad = {
  interfaces: [{ source: "snmp1", sourceName: "edge-router SNMP", ifIndex: 1, name: "ether1", speed: 1e9 }],
  points: Array.from({ length: 10 }, (_, i) => ({
    t: new Date(start + i * step).toISOString(),
    inBps: i === 5 ? 96e6 : 5e6,
    outBps: 1e6,
    inBytes: 1000,
    outBytes: 100,
  })),
  flows: false,
  exporters: [],
  stepSeconds: 60,
  line: { downBps: 0, upBps: 0, fromSetting: false },
  total: { inBytes: 10_000, outBytes: 1000, seconds: 600 },
}

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(() =>
      Promise.resolve(
        new Response(JSON.stringify({ result: { items: [] } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    ),
  )
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
  }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function Where() {
  const { search } = useLocation()
  return <output aria-label="where">{search}</output>
}

describe("the WAN load card", () => {
  it("keeps who used the line for a window, and the popover zooms and pivots it", async () => {
    const user = userEvent.setup()
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    client.setQueryData(["session"], { username: "ann", permissions: ["read"] })
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/?range=1h"]}>
          <Where />
          <WANLoadCard wan={wan} fetched={start + 20 * step} />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    screen.getByRole("group", { name: /^Chart\./ }).focus()
    await user.keyboard("{ArrowLeft}")
    // The existing panel with who used the line is still there, for the same window...
    expect(await screen.findByRole("heading", { name: /^Who used the line/ })).toBeTruthy()
    // ...and its two window actions now live in the popover.
    expect(screen.queryByRole("button", { name: "Show this window everywhere" })).toBeNull()
    expect(screen.getByRole("link", { name: "Flows" })).toBeTruthy()
    await user.click(screen.getByRole("button", { name: "Zoom everything to this window" }))
    const zoomed = new URLSearchParams(screen.getByLabelText("where").textContent!)
    expect(zoomed.get("from")).toMatch(/^2026-12-17T16:\d\d:00Z$/)
    expect(zoomed.get("to")).toMatch(/^2026-12-17T16:\d\d:00Z$/)
  })
})
