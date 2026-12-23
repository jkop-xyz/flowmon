// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, within } from "@testing-library/react"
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

const talker = {
  host: "192.168.88.52",
  remoteIp: "198.51.100.10",
  protocol: 6,
  servicePort: 443,
  receivedBytes: 900,
  sentBytes: 100,
  internalBytes: 0,
  totalBytes: 1000,
}

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) => {
      const path = String(url).split("?")[0]
      const body =
        path === "/api/sources"
          ? { kinds: [], sources: [] }
          : path === "/api/overview/top"
            ? { result: { items: [talker] } }
            : { result: { items: [] }, names: {} }
      return Promise.resolve(
        new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }),
      )
    }),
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
  const { pathname, search } = useLocation()
  return (
    <>
      <output aria-label="page">{pathname}</output>
      <output aria-label="where">{search}</output>
    </>
  )
}

function renderCard(load = wan) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["session"], { username: "ann", permissions: ["read"] })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/?range=1h"]}>
        <Where />
        <WANLoadCard wan={load} fetched={start + 20 * step} />
        <p>Outside the card</p>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe("the WAN load card", () => {
  it("keeps who used the line for a window, and the popover zooms and pivots it", async () => {
    const user = userEvent.setup()
    renderCard()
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

  it("has a Clear button on the popover that clears the window, and the panel with it", async () => {
    const user = userEvent.setup()
    renderCard()
    const chart = screen.getByRole("group", { name: /^Chart\./ })
    chart.focus()
    await user.keyboard("{ArrowLeft}")
    const popover = await screen.findByRole("group", { name: /^Selected window/ })
    await screen.findByRole("heading", { name: /^Who used the line/ })
    await user.click(within(popover).getByRole("button", { name: "Clear" }))
    expect(screen.queryByRole("group", { name: /^Selected window/ })).toBeNull()
    expect(screen.queryByRole("heading", { name: /^Who used the line/ })).toBeNull()
    expect(document.activeElement).toBe(chart)
  })

  it("says how much of the traffic Flows account for, and links to the reason when it is little", () => {
    const withFlows = (share: number) => ({
      ...wan,
      flows: true,
      points: wan.points.map((p) => ({ ...p, flowInBps: p.inBps * share, flowOutBps: p.outBps * share })),
    })
    renderCard(withFlows(0.97))
    expect(screen.getByText(/Flows account for about 97 % of this traffic/)).toBeTruthy()
    expect(screen.queryByRole("link", { name: "hardware offload" })).toBeNull()
    cleanup()
    renderCard(withFlows(0.4))
    expect(screen.getByText(/Flows account for about 40 % of this traffic/)).toBeTruthy()
    expect(screen.getByRole("link", { name: "hardware offload" })).toBeTruthy()
  })

  it("keeps the window when a link in the panel is pressed", async () => {
    const user = userEvent.setup()
    renderCard()
    screen.getByRole("group", { name: /^Chart\./ }).focus()
    await user.keyboard("{ArrowLeft}")
    await screen.findByRole("group", { name: /^Selected window/ })
    const remotes = (await screen.findByRole("heading", { name: "Remote IPs" })).parentElement!
    await user.click(await within(remotes).findByRole("link", { name: /198\.51\.100\.10/ }))
    expect(screen.getByLabelText("page").textContent).toBe("/remote/198.51.100.10")
  })

  it("closes only the popover on a press outside the card, and the panel's Clear clears the window", async () => {
    const user = userEvent.setup()
    renderCard()
    screen.getByRole("group", { name: /^Chart\./ }).focus()
    await user.keyboard("{ArrowLeft}")
    await screen.findByRole("group", { name: /^Selected window/ })
    await user.click(screen.getByText("Outside the card"))
    expect(screen.queryByRole("group", { name: /^Selected window/ })).toBeNull()
    expect(screen.getByRole("heading", { name: /^Who used the line/ })).toBeTruthy()
    await user.click(screen.getByRole("button", { name: "Clear the selection" }))
    expect(screen.queryByRole("heading", { name: /^Who used the line/ })).toBeNull()
  })
})
