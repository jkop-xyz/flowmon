// @vitest-environment jsdom
import { onlineManager, QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AppLayout } from "@/components/app-layout"
import { Page } from "@/components/page"
import { AuthGate } from "@/components/auth-gate"
import { ThemeProvider } from "@/components/theme-provider"
import { TooltipProvider } from "@/components/ui/tooltip"
import { createQueryClient } from "@/lib/query-client"

/** Flowmon as the browser sees it: answering, refusing with its own JSON, or not reachable at all. */
type Server = "up" | "down" | "proxy-503" | "app-store-503" | "unauthorized" | "setup"
let server: Server = "up"
let calls: string[] = []
/** One path that answers with a proxy's 502 while everything else is fine. */
let broken: string | null = null

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

function answer(path: string): Response | Promise<Response> {
  calls.push(path)
  if (path === broken) return new Response("<html>Bad Gateway</html>", { status: 502 })
  if (server === "down") return Promise.reject(new TypeError("Failed to fetch"))
  if (server === "proxy-503") return new Response("<html>Service Unavailable</html>", { status: 503 })
  if (server === "app-store-503") return json({ error: "the App Store isn't available" }, 503)
  if (path === "/api/setup/status") return json(server === "setup" ? { step: "database", sslModes: [] } : { step: "done" })
  if (path === "/api/auth/session") {
    return server === "unauthorized" ? json({ error: "unauthenticated" }, 401) : json({ user: { username: "ann", permissions: ["read"] } })
  }
  if (path === "/api/health") return json({ status: "ok", version: "2.8.0" })
  if (path === "/api/exporters") return json({ exporters: [], listeners: [] })
  if (path === "/api/sources") return json({ kinds: [], sources: [] })
  if (path === "/api/exporters/options" || path === "/api/notifications/channels") return json([])
  return json({})
}

beforeEach(() => {
  server = "up"
  broken = null
  calls = []
  vi.useFakeTimers({ shouldAdvanceTime: true })
  vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => answer(String(input))))
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {} }))
  Element.prototype.scrollIntoView = () => {}
})
afterEach(() => {
  cleanup()
  onlineManager.setOnline(true)
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))

function renderGate() {
  const client = createQueryClient()
  render(
    <QueryClientProvider client={client}>
      <AuthGate>
        <p>The app</p>
      </AuthGate>
    </QueryClientProvider>,
  )
  return client
}

describe("first load", () => {
  it("says it can't reach Flowmon when the browser gets no answer", async () => {
    server = "down"
    renderGate()
    await advance(10)
    expect(screen.getByText("Can't reach Flowmon")).toBeTruthy()
    expect(screen.queryByText("The App Store isn't available")).toBeNull()
  })

  it("says it can't reach Flowmon when a proxy answers for it", async () => {
    server = "proxy-503"
    renderGate()
    await advance(10)
    expect(screen.getByText("Can't reach Flowmon")).toBeTruthy()
  })

  it("blames the App Store only when Flowmon itself says so", async () => {
    server = "app-store-503"
    renderGate()
    await advance(10)
    expect(screen.getByText("The App Store isn't available")).toBeTruthy()
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
  })

  it("opens by itself, within seconds, once Flowmon answers", async () => {
    server = "down"
    renderGate()
    await advance(10)
    expect(screen.getByText("Can't reach Flowmon")).toBeTruthy()
    server = "up"
    await advance(3500)
    expect(screen.getByText("The app")).toBeTruthy()
  })
})

describe("a loaded app", () => {
  it("is kept when the session check later fails", async () => {
    const client = renderGate()
    await advance(10)
    expect(screen.getByText("The app")).toBeTruthy()
    server = "down"
    await act(() => client.refetchQueries({ queryKey: ["session"] }))
    await advance(10)
    expect(screen.getByText("The app")).toBeTruthy()
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
  })

  it("still ends the session on a 401", async () => {
    const client = renderGate()
    await advance(10)
    expect(screen.getByText("The app")).toBeTruthy()
    server = "unauthorized"
    await act(() => client.refetchQueries({ queryKey: ["session"] }))
    await advance(10)
    expect(screen.queryByText("The app")).toBeNull()
    expect(screen.getByRole("button", { name: "Log in" })).toBeTruthy()
  })
})

describe("focus when the app opens", () => {
  function renderSignedApp() {
    const client = createQueryClient()
    render(
      <QueryClientProvider client={client}>
        <ThemeProvider><TooltipProvider>
          <AuthGate>
            <MemoryRouter initialEntries={["/hosts"]}>
              <Routes>
                <Route element={<AppLayout />}>
                  <Route path="*" element={<Page>Page body</Page>} />
                </Route>
              </Routes>
            </MemoryRouter>
          </AuthGate>
        </TooltipProvider></ThemeProvider>
      </QueryClientProvider>,
    )
    return client
  }

  it("is left alone on a plain first load", async () => {
    renderSignedApp()
    await advance(10)
    expect(screen.getByRole("heading", { level: 1 })).toBeTruthy()
    expect(document.activeElement).toBe(document.body)
  })

  it("names the setup screen once, since its heading already says Flowmon", async () => {
    server = "setup"
    renderSignedApp()
    await advance(10)
    expect(document.title).toBe("Set up Flowmon")
  })

  it("moves to the page's heading right after a sign-in", async () => {
    server = "unauthorized"
    const client = renderSignedApp()
    await advance(10)
    expect(screen.getByRole("button", { name: "Log in" })).toBeTruthy()
    server = "up"
    await act(() => client.invalidateQueries())
    await advance(10)
    expect(document.activeElement).toBe(screen.getByRole("heading", { level: 1 }))
  })
})

describe("the connection while the app is open", () => {
  function renderApp() {
    const client = createQueryClient()
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <ThemeProvider><TooltipProvider>
            <Routes>
              <Route element={<AppLayout />}>
                <Route path="*" element={<p>Page body</p>} />
              </Route>
            </Routes>
          </TooltipProvider></ThemeProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    )
    return client
  }

  it("shows Live with when the data last arrived", async () => {
    renderApp()
    await advance(10)
    expect(screen.getByText(/^Live · updated \d+ s ago$/)).toBeTruthy()
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
    await advance(7000)
    expect(screen.getByText(/^Live · updated [5-9] s ago$/)).toBeTruthy()
  })

  it("keeps the page through an outage, says so once, and clears within seconds of recovery", async () => {
    const client = renderApp()
    await advance(10)
    const status = () => screen.getAllByRole("status").map((el) => el.textContent).join("")

    server = "down"
    await act(() => client.refetchQueries({ queryKey: ["health"] }))
    await advance(1500)
    expect(screen.getByText(/^Reconnecting · data from /)).toBeTruthy()
    expect(screen.getByText("Can't reach Flowmon")).toBeTruthy()
    expect(screen.getByText("Page body")).toBeTruthy()
    expect(screen.getByText("Page body").parentElement!.className).toContain("stale")
    expect(status()).toMatch(/^Can't reach Flowmon\. Showing data from /)

    // Nothing more is announced while it stays down.
    const first = status()
    await advance(10_000)
    expect(status()).toBe(first)
    const healthCalls = calls.filter((c) => c === "/api/health").length
    expect(healthCalls).toBeGreaterThan(2)

    server = "up"
    await advance(4500)
    expect(screen.getByText(/^Live · updated /)).toBeTruthy()
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
    expect(screen.getByText("Page body").parentElement!.className).not.toContain("stale")
    expect(status()).toBe("Flowmon is back. The data is live again.")
  })

  it("tries again at once when asked", async () => {
    const client = renderApp()
    await advance(10)
    server = "down"
    await act(() => client.refetchQueries({ queryKey: ["health"] }))
    await advance(1500)
    expect(screen.getByText("Can't reach Flowmon")).toBeTruthy()
    server = "up"
    await act(async () => {
      await userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(screen.getByRole("button", { name: "Try now" }))
    })
    await advance(1500)
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
  })

  it("does not call Flowmon down for an answer Flowmon wrote itself", async () => {
    const client = renderApp()
    await advance(10)
    server = "app-store-503"
    await act(() => client.refetchQueries({ queryKey: ["health"] }))
    await advance(1500)
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
    expect(screen.getByText(/^Live · /)).toBeTruthy()
  })

  it("is not Reconnecting while one endpoint fails and the rest answer, and asks for no more than when all answer", async () => {
    const quiet = async () => {
      renderApp()
      await advance(10)
      const before = calls.length
      await advance(60_000)
      cleanup()
      return calls.slice(before).filter((c) => c !== "/api/status")
    }
    const baseline = await quiet()
    broken = "/api/status"
    calls = []
    renderApp()
    await advance(10)
    const before = calls.length
    await advance(60_000)
    expect(screen.queryByText(/Reconnecting/)).toBeNull()
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
    expect(screen.getByText(/^Live · /)).toBeTruthy()
    // The failing endpoint retries on its own interval; nothing else is asked for because of it.
    const others = calls.slice(before).filter((c) => c !== "/api/status")
    expect(others.length).toBeLessThanOrEqual(baseline.length + 2)
  })

  it("counts a browser that is offline as unreachable, and Live again once it is back", async () => {
    renderApp()
    await advance(10)
    expect(screen.getByText(/^Live · /)).toBeTruthy()
    act(() => onlineManager.setOnline(false))
    await advance(10)
    expect(screen.getByText(/^Reconnecting · data from /)).toBeTruthy()
    act(() => onlineManager.setOnline(true))
    await advance(10)
    expect(screen.getByText(/^Live · /)).toBeTruthy()
  })

  it("announces the lost connection once: the banner is a region, not an alert", async () => {
    const client = renderApp()
    await advance(10)
    server = "down"
    await act(() => client.refetchQueries({ queryKey: ["health"] }))
    await advance(1500)
    expect(screen.getByRole("region", { name: "Connection" }).textContent).toContain("Can't reach Flowmon")
    expect(screen.queryByRole("alert")).toBeNull()
  })

  it("does not treat a bug in a queryFn as an outage", async () => {
    const client = renderApp()
    await advance(10)
    await act(() => client.fetchQuery({ queryKey: ["buggy"], queryFn: () => Promise.reject(new TypeError("x is undefined")), retry: false }).catch(() => {}))
    await advance(1500)
    expect(screen.queryByText("Can't reach Flowmon")).toBeNull()
  })
})
