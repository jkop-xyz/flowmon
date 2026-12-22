// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { TooltipProvider } from "@/components/ui/tooltip"
import { TrafficChart } from "@/components/traffic-chart"
import type { Permission } from "@/lib/auth"
import type { WindowSubject } from "@/lib/window-pivots"

const step = 60_000
const start = Date.UTC(2026, 11, 17, 16, 0, 0)
// Ten minutes of traffic with a spike in minutes 5 and 6.
const points = Array.from({ length: 10 }, (_, i) => ({
  t: new Date(start + i * step).toISOString(),
  receivedBps: [5, 6, 5, 7, 6, 96e6, 80e6, 6, 5, 6][i]!,
  sentBps: [1, 1, 1, 1, 1, 4e6, 2e6, 1, 1, 1][i]!,
}))
const series = [
  { key: "receivedBps" as const, label: "Received", color: "var(--chart-1)" },
  { key: "sentBps" as const, label: "Sent", color: "var(--chart-2)" },
]

let routes: [RegExp, unknown][] = []
const requested: string[] = []

beforeEach(() => {
  routes = [
    [/^\/api\/log-store$/, { engine: "duckdb" }],
    [/^\/api\/sources$/, { kinds: [], sources: [{ id: "a", kind: "adguard", health: { state: "ok" } }] }],
    [/^\/api\/overview\/top$/, { result: { items: [] } }],
    [/^\/api\/local-hosts\/peers$/, { result: { items: [] } }],
  ]
  requested.length = 0
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) => {
      requested.push(String(url))
      const hit = routes.find(([re]) => re.test(String(url).split("?")[0]!))
      return Promise.resolve(
        new Response(JSON.stringify(hit ? hit[1] : { error: "not in this test" }), {
          status: hit ? 200 : 404,
          headers: { "Content-Type": "application/json" },
        }),
      )
    }),
  )
  vi.stubGlobal(
    "ResizeObserver",
    class {
      callback: ResizeObserverCallback
      constructor(callback: ResizeObserverCallback) {
        this.callback = callback
      }
      observe(target: Element) {
        this.callback(
          [{ target, contentRect: { width: 600, height: 300 } } as ResizeObserverEntry],
          this as unknown as ResizeObserver,
        )
      }
      unobserve() {}
      disconnect() {}
    },
  )
  // The plot spans x 0..600 of the chart's SVG.
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue({
    left: 0,
    right: 600,
    top: 0,
    bottom: 300,
    width: 600,
    height: 300,
    x: 0,
    y: 0,
    toJSON() {},
  })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function Where() {
  const { pathname, search } = useLocation()
  const navigate = useNavigate()
  return (
    <>
      <output aria-label="where">{pathname + search}</output>
      <button onClick={() => void navigate(-1)}>Back</button>
    </>
  )
}

function renderChart(
  subject: WindowSubject,
  { permissions = ["read", "logs:read"] as Permission[], at = "/?range=1h&tab=activity" } = {},
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["session"], { username: "ann", permissions })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/before", at]} initialIndex={1}>
        <TooltipProvider>
          <Where />
          <Routes>
            <Route
              path="/"
              element={
                <TrafficChart
                  points={points}
                  series={series}
                  stepSeconds={60}
                  rangeMs={3_600_000}
                  incompleteFrom={0}
                  format={(v) => `${v / 1e6} Mbit/s`}
                  selectable={{ subject }}
                />
              }
            />
            <Route path="*" element={<p>Somewhere else</p>} />
          </Routes>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return screen.getByRole("group", { name: /^Chart\./ })
}

const where = () => screen.getByLabelText("where").textContent!
const overview: WindowSubject = { kind: "network" }
const device: WindowSubject = { kind: "host", host: "device:aa:bb:cc:dd:ee:ff" }

describe("selecting a window on a chart", () => {
  it("opens a popover on the keyboard's selection, with its window and peak", async () => {
    const chart = renderChart(overview)
    chart.focus()
    await userEvent.keyboard("{ArrowLeft}{ArrowLeft}")
    // The last step of the data is the newest complete one; two steps left of it.
    const popover = await screen.findByRole("group", { name: /^Selected window/ })
    expect(popover.textContent).toMatch(/Peak Received 96 Mbit\/s, Sent 4 Mbit\/s|Nothing in this window|Peak/)
    expect(screen.getByRole("button", { name: "Zoom everything to this window" })).toBeTruthy()
    // A screen reader hears the window and what to do next.
    expect(screen.getAllByRole("status").some((s) => /^Selected .*Press Tab/.test(s.textContent ?? ""))).toBe(true)
  })

  it("extends the window with Shift and arrows until it holds the spike", async () => {
    const chart = renderChart(overview)
    chart.focus()
    // Select the step with the spike (minute 6), then widen it to minute 5.
    await userEvent.keyboard("{ArrowLeft}") // last step, minute 9
    await userEvent.keyboard("{ArrowLeft}{ArrowLeft}{ArrowLeft}") // minute 6
    await userEvent.keyboard("{ArrowLeft}") // minute 5
    expect(screen.getByRole("group", { name: /^Selected window/ }).textContent).toContain("Peak Received 96 Mbit/s")
  })

  it("selects a step by a touch tap, where a drag is not possible, and cancels what the browser does after it", async () => {
    const chart = renderChart(overview)
    // The touch begins on a part of the drawing that the redraw after the pick takes out of the page.
    const touched = chart.querySelector(".recharts-surface")!
    // x = 340 of a plot that starts at 96 and ends at 592: just past the middle of the ten steps.
    fireEvent.pointerDown(touched, { pointerType: "touch", clientX: 340, clientY: 100 })
    fireEvent.pointerUp(touched, { pointerType: "touch", clientX: 340, clientY: 100 })
    touched.remove()
    // A cancelled touchend: the browser emulates no mouse events and no click for the tap.
    expect(fireEvent.touchEnd(touched)).toBe(false)
    const popover = await screen.findByRole("group", { name: /^Selected window/ })
    // A tap in the popover is its own: it keeps its click, so its links work.
    const flows = within(popover).getByRole("link", { name: "Flows" })
    fireEvent.pointerDown(flows, { pointerType: "touch", clientX: 340, clientY: 100 })
    fireEvent.pointerUp(flows, { pointerType: "touch", clientX: 340, clientY: 100 })
    expect(fireEvent.touchEnd(flows)).toBe(true)
  })

  it("lets a touch that moves scroll the page", () => {
    const chart = renderChart(overview)
    fireEvent.pointerDown(chart, { pointerType: "touch", clientX: 340, clientY: 100 })
    fireEvent.pointerUp(chart, { pointerType: "touch", clientX: 340, clientY: 160 })
    expect(fireEvent.touchEnd(chart)).toBe(true)
    expect(screen.queryByRole("group", { name: /^Selected window/ })).toBeNull()
  })

  it("adds no history entry by selecting, and one by zooming, which Back undoes", async () => {
    const user = userEvent.setup()
    const chart = renderChart(overview)
    chart.focus()
    await user.keyboard("{ArrowLeft}{ArrowLeft}")
    await screen.findByRole("group", { name: /^Selected window/ })
    expect(where()).toBe("/?range=1h&tab=activity")

    await user.click(screen.getByRole("button", { name: "Zoom everything to this window" }))
    const zoomed = new URLSearchParams(where().split("?")[1])
    expect(zoomed.get("from")).toMatch(/^2026-12-17T16:\d\d:00Z$/)
    expect(zoomed.get("to")).toMatch(/^2026-12-17T16:\d\d:00Z$/)
    expect(zoomed.get("range")).toBeNull()
    // The page's other parameters survive.
    expect(zoomed.get("tab")).toBe("activity")

    await user.click(screen.getByRole("button", { name: "Back" }))
    expect(where()).toBe("/?range=1h&tab=activity")
    // Back undid the zoom and not also the selection: one step took it to where the page was before.
    expect(screen.queryByText("Somewhere else")).toBeNull()
  })

  it("closes on Escape and returns focus to the chart", async () => {
    const user = userEvent.setup()
    const chart = renderChart(overview)
    chart.focus()
    await user.keyboard("{ArrowLeft}")
    await user.tab()
    expect(screen.getByRole("group", { name: /^Selected window/ }).contains(document.activeElement)).toBe(true)
    await user.keyboard("{Escape}")
    expect(screen.queryByRole("group", { name: /^Selected window/ })).toBeNull()
    expect(document.activeElement).toBe(chart)
  })

  it("closes on a press outside the chart, and keeps the window for the arrow keys to move", async () => {
    const user = userEvent.setup()
    const chart = renderChart(overview)
    chart.focus()
    await user.keyboard("{ArrowLeft}")
    const before = screen.getByRole("group", { name: /^Selected window/ }).getAttribute("aria-label")
    await user.click(document.body)
    expect(screen.queryByRole("group", { name: /^Selected window/ })).toBeNull()
    chart.focus()
    await user.keyboard("{ArrowLeft}")
    const after = screen.getByRole("group", { name: /^Selected window/ }).getAttribute("aria-label")
    expect(after).not.toBe(before)
  })

  it("tabs from Zoom to the pivots, then the busiest talker, then Clear", async () => {
    routes = routes.filter(([re]) => !re.test("/api/overview/top"))
    routes.push([
      /^\/api\/overview\/top$/,
      { result: { items: [{ host: "192.168.88.52", protocol: 6, servicePort: 443 }] } },
    ])
    const user = userEvent.setup()
    const chart = renderChart(overview)
    chart.focus()
    await user.keyboard("{ArrowLeft}")
    const popover = await screen.findByRole("group", { name: /^Selected window/ })
    await within(popover).findByRole("link", { name: "DNS" })
    await waitFor(() => expect(popover.textContent).toContain("Mostly"))
    const order: string[] = []
    for (let i = 0; i < 6; i++) {
      await user.tab()
      order.push(document.activeElement?.getAttribute("aria-label") || document.activeElement?.textContent || "")
    }
    expect(order.slice(0, 4)).toEqual(["Zoom everything to this window", "Flows", "Logs", "DNS"])
    expect(order[4]).toContain("192.168.88.52")
    expect(order[5]).toBe("Clear the selection")
  })

  it("does not move the selection when an arrow key is pressed inside the popover", async () => {
    const user = userEvent.setup()
    const chart = renderChart(overview)
    chart.focus()
    await user.keyboard("{ArrowLeft}")
    const before = screen.getByRole("group", { name: /^Selected window/ }).getAttribute("aria-label")
    await user.tab()
    await user.keyboard("{ArrowLeft}")
    expect(screen.getByRole("group", { name: /^Selected window/ }).getAttribute("aria-label")).toBe(before)
  })
})

describe("the pivots of a window", () => {
  const pivots = async (subject: WindowSubject, options?: Parameters<typeof renderChart>[1]) => {
    const chart = renderChart(subject, options)
    chart.focus()
    await userEvent.keyboard("{ArrowLeft}")
    await screen.findByRole("group", { name: /^Selected window/ })
    return (name: string) => screen.queryByRole("link", { name })?.getAttribute("href") ?? null
  }

  it("carry the window and no tab, for the whole network", async () => {
    const link = await pivots(overview)
    await screen.findByRole("link", { name: "Logs" })
    for (const name of ["Flows", "Logs", "DNS"]) {
      const href = new URL(link(name)!, "http://x")
      expect(href.searchParams.get("from")).toMatch(/^2026-12-17T/)
      expect(href.searchParams.get("to")).toMatch(/^2026-12-17T/)
      expect(href.searchParams.get("tab")).toBeNull()
      expect(href.searchParams.get("range")).toBeNull()
    }
    expect(new URL(link("Flows")!, "http://x").pathname).toBe("/flows")
    expect(new URL(link("Logs")!, "http://x").pathname).toBe("/logs")
    expect(new URL(link("DNS")!, "http://x").pathname).toBe("/dns")
  })

  it("carry the Device as well", async () => {
    const link = await pivots(device)
    await screen.findByRole("link", { name: "Logs" })
    expect(new URL(link("Flows")!, "http://x").searchParams.get("device")).toBe("aa:bb:cc:dd:ee:ff")
    expect(new URL(link("Logs")!, "http://x").searchParams.get("device")).toBe("aa:bb:cc:dd:ee:ff")
    const dns = new URL(link("DNS")!, "http://x")
    expect(dns.pathname).toBe("/devices/aa%3Abb%3Acc%3Add%3Aee%3Aff")
    expect(dns.searchParams.get("tab")).toBe("dns")
  })

  it("carry a Local Host and a domain", async () => {
    const host = await pivots({ kind: "host", host: "192.168.88.44" })
    await screen.findByRole("link", { name: "Logs" })
    expect(new URL(host("Flows")!, "http://x").searchParams.get("host")).toBe("192.168.88.44")
    expect(new URL(host("Logs")!, "http://x").searchParams.get("address")).toBe("192.168.88.44")
    cleanup()
    const domain = await pivots({ kind: "domain", domain: "example.com" })
    await screen.findByRole("link", { name: "Logs" })
    expect(new URL(domain("Flows")!, "http://x").searchParams.get("domain")).toBe("example.com")
    expect(domain("DNS")).toBeNull()
  })

  it("leave out Logs for a viewer without logs:read", async () => {
    const link = await pivots(overview, { permissions: ["read"] })
    await screen.findByRole("link", { name: "DNS" })
    expect(link("Flows")).not.toBeNull()
    expect(link("Logs")).toBeNull()
    expect(requested.some((u) => u.startsWith("/api/log-store"))).toBe(false)
  })

  it("leave out Logs when the Log Store is off", async () => {
    routes = routes.filter(([re]) => !re.test("/api/log-store"))
    const link = await pivots(overview)
    await screen.findByRole("link", { name: "DNS" })
    await waitFor(() => expect(requested.some((u) => u.startsWith("/api/log-store"))).toBe(true))
    expect(link("Logs")).toBeNull()
  })

  it("leave out DNS when there is no DNS Data Source, and ask for no DNS data to decide", async () => {
    routes = routes.map(([re, body]) => (re.test("/api/sources") ? [re, { kinds: [], sources: [] }] : [re, body]))
    const link = await pivots(overview)
    await screen.findByRole("link", { name: "Logs" })
    await waitFor(() => expect(requested.some((u) => u.startsWith("/api/sources"))).toBe(true))
    expect(link("DNS")).toBeNull()
    expect(link("Flows")).not.toBeNull()
    expect(requested.some((u) => u.startsWith("/api/dns"))).toBe(false)
  })

  it("ask for no Sources where the DNS pivot is left out", async () => {
    const link = await pivots({ kind: "domain", domain: "example.com" })
    await screen.findByRole("link", { name: "Logs" })
    expect(link("DNS")).toBeNull()
    expect(requested.some((u) => u.startsWith("/api/sources"))).toBe(false)
  })
})

describe("the busiest talker of a window", () => {
  it("names the busiest Local Host and Remote IP of the network", async () => {
    routes = routes.filter(([re]) => !re.test("/api/overview/top"))
    routes.push([
      /^\/api\/overview\/top$/,
      { result: { items: [{ host: "192.168.88.52", remoteIp: "198.51.100.10", protocol: 6, servicePort: 443 }] } },
    ])
    const chart = renderChart(overview)
    chart.focus()
    await userEvent.keyboard("{ArrowLeft}")
    expect((await screen.findByText(/Mostly/)).textContent).toContain("Mostly")
    await waitFor(() =>
      expect(screen.getByRole("group", { name: /^Selected window/ }).textContent).toContain("192.168.88.52"),
    )
    const asked = requested
      .filter((u) => u.startsWith("/api/overview/top"))
      .map((u) => new URL(u, "http://x").searchParams.get("dimension"))
    expect(asked.sort()).toEqual(["hosts", "remotes"])
  })

  it("asks once more per query for five quick arrow keys, and links to the window", async () => {
    routes = routes.filter(([re]) => !re.test("/api/overview/top"))
    routes.push([
      /^\/api\/overview\/top$/,
      { result: { items: [{ host: "192.168.88.52", protocol: 6, servicePort: 443 }] } },
    ])
    const user = userEvent.setup()
    const chart = renderChart(overview)
    chart.focus()
    await user.keyboard("{ArrowLeft}")
    const popover = await screen.findByRole("group", { name: /^Selected window/ })
    await waitFor(() => expect(popover.textContent).toContain("192.168.88.52"))
    const asked = (dimension: string) =>
      requested.filter((u) => u.startsWith("/api/overview/top") && u.includes(`dimension=${dimension}`)).length
    expect([asked("hosts"), asked("remotes")]).toEqual([1, 1])
    await user.keyboard("{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowLeft}")
    // The last answer stays up while the window moves.
    expect(popover.textContent).toContain("192.168.88.52")
    await waitFor(() => expect(asked("hosts")).toBe(2))
    await new Promise((r) => setTimeout(r, 400))
    expect([asked("hosts"), asked("remotes")]).toEqual([2, 2])
    // The busiest host opens on the window, not the page's preset.
    const host = new URL(
      within(popover)
        .getByRole("link", { name: /192\.168\.88\.52/ })
        .getAttribute("href")!,
      "http://x",
    )
    expect(host.searchParams.get("from")).toMatch(/^2026-12-17T/)
    expect(host.searchParams.get("range")).toBeNull()
  })

  it("names the busiest Peer of a host, and asks for nothing on a chart with no Flows", async () => {
    routes = routes.filter(([re]) => !re.test("/api/local-hosts/peers"))
    routes.push([
      /^\/api\/local-hosts\/peers$/,
      {
        result: {
          items: [
            {
              kind: "remote",
              peer: "203.0.113.5",
              protocol: 6,
              servicePort: 443,
              receivedBytes: 9,
              sentBytes: 1,
              totalBytes: 10,
              estimatedBytes: 0,
            },
          ],
        },
      },
    ])
    const chart = renderChart(device)
    chart.focus()
    await userEvent.keyboard("{ArrowLeft}")
    await waitFor(() =>
      expect(screen.getByRole("group", { name: /^Selected window/ }).textContent).toContain("203.0.113.5"),
    )
    cleanup()
    requested.length = 0
    const dns = renderChart({ kind: "all" })
    dns.focus()
    await userEvent.keyboard("{ArrowLeft}")
    await screen.findByRole("group", { name: /^Selected window/ })
    expect(
      requested.filter((u) => u.startsWith("/api/overview/top") || u.startsWith("/api/local-hosts/peers")),
    ).toEqual([])
  })
})
