// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { BrowserRouter, Link, MemoryRouter, Navigate, Route, Routes, useNavigate, useSearchParams } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AppLayout } from "@/components/app-layout"
import { Page } from "@/components/page"
import { ThemeProvider } from "@/components/theme-provider"
import { TooltipProvider } from "@/components/ui/tooltip"
import { usePageSubject } from "@/hooks/use-page-subject"
import { documentTitle } from "@/lib/navigation"
import { createQueryClient } from "@/lib/query-client"
import { expectLinksCarryOnlyShared, sharedQuery, strayQuery } from "@/test/in-app-links"

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200 })

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL) => {
      const path = String(input)
      if (path === "/api/auth/session") return json({ user: { username: "ann", permissions: ["read"] } })
      if (path === "/api/health") return json({ status: "ok", version: "2.8.0" })
      if (path === "/api/exporters") return json({ exporters: [], listeners: [] })
      if (path === "/api/sources") return json({ kinds: [], sources: [] })
      if (path.startsWith("/api/status")) return json({})
      return json([])
    }),
  )
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {} }))
  Element.prototype.scrollIntoView = () => {}
})
afterEach(() => {
  cleanup()
  document.title = ""
  vi.unstubAllGlobals()
})

function Device() {
  usePageSubject("printer-1")
  return <Page>Its traffic</Page>
}

function Links() {
  const navigate = useNavigate()
  return (
    <>
      <Link to="/hosts">to Devices</Link>
      <Link to="/hosts?range=1h">same page, another range</Link>
      <Link to="/hosts#traffic">same page, an anchor</Link>
      <Link to="/old">an old address</Link>
      <Link to="/devices/aa:bb">a Device</Link>
      <Link to="/hosts#row-3">a row on another page</Link>
      <Link to="/settings/retention">Retention</Link>
      <button onClick={() => navigate("/hosts", { replace: true })}>replace</button>
    </>
  )
}

function Home() {
  return (
    <Page>
      <Links />
    </Page>
  )
}

/** A page whose sub-pages share one element, as Settings and the Notifications tabs do. */
function SubPages() {
  return (
    <Page>
      <Link to="/settings/stores">Stores</Link>
      <Link to="/settings/retention">Retention</Link>
    </Page>
  )
}

function renderApp(at = "/") {
  render(
    <ThemeProvider>
    <QueryClientProvider client={createQueryClient()}>
      <TooltipProvider>
        <MemoryRouter initialEntries={[at]}>
          <Routes>
            <Route element={<AppLayout />}>
              <Route path="/" element={<Home />} />
              <Route path="/hosts" element={<Page><Links /></Page>} />
              <Route path="/settings/:tab" element={<SubPages />} />
              <Route path="/old" element={<Navigate to="/hosts" replace />} />
              <Route path="/devices/:mac" element={<Device />} />
            </Route>
          </Routes>
        </MemoryRouter>
      </TooltipProvider>
    </QueryClientProvider>
    </ThemeProvider>,
  )
}

const h1 = () => screen.getByRole("heading", { level: 1 })

describe("the page's structure", () => {
  it("has one main, with the header outside it, and one nav named Main", async () => {
    renderApp()
    await screen.findByRole("navigation", { name: "Main" })
    const main = screen.getByRole("main")
    expect(screen.getAllByRole("main")).toHaveLength(1)
    expect(main.contains(screen.getByRole("banner"))).toBe(false)
    expect(within(main).getAllByRole("heading", { level: 1 })).toHaveLength(1)
    expect(screen.getAllByRole("navigation", { name: "Main" })).toHaveLength(1)
  })

  it("starts with a skip link that moves focus to the page", async () => {
    const user = userEvent.setup()
    renderApp()
    await user.tab()
    const skip = screen.getByRole("link", { name: "Skip to content" })
    expect(document.activeElement).toBe(skip)
    await user.keyboard("{Enter}")
    expect(document.activeElement).toBe(screen.getByRole("main"))
  })

  it("makes a card's title a heading below the page's", async () => {
    const { Card, CardTitle } = await import("@/components/ui/card")
    render(
      <Card>
        <CardTitle>Traffic</CardTitle>
      </Card>,
    )
    expect(screen.getByRole("heading", { name: "Traffic", level: 2 })).toBeTruthy()
  })
})

describe("the links around the page", () => {
  const status = {
    appStore: { driver: "sqlite" },
    flowStore: { engine: "DuckDB" },
    logStore: { engine: "DuckDB", retrying: true },
  }

  it("keep the time range and Exporter in the sidebar, the banners, the footer and the user menu, without the page's filters", async () => {
    const answer = vi.mocked(fetch).getMockImplementation()!
    vi.mocked(fetch).mockImplementation((input, init) => (String(input).startsWith("/api/status") ? Promise.resolve(json(status)) : answer(input, init)))
    const user = userEvent.setup()
    renderApp(`/devices/aa:bb?${sharedQuery}&${strayQuery}`)
    await screen.findByRole("link", { name: /^App Store: / })
    // The logo starts over, on the Overview as it opens the first time.
    const logo = screen.getByRole("link", { name: "Flowmon" })
    expect(logo.getAttribute("href")).toBe("/")
    logo.remove()
    const hrefs = expectLinksCarryOnlyShared()
    expect(hrefs).toContain(`/flows?${sharedQuery}`)
    expect(hrefs).toContain(`/settings?${sharedQuery}#app-store`)
    // The banner of a Log Store that can't be written.
    expect(within(screen.getByRole("main")).getByRole("link").getAttribute("href")).toBe(`/settings?${sharedQuery}#log-store`)

    await user.click(screen.getByRole("button", { name: "Account" }))
    expect((await screen.findByRole("menuitem", { name: /Profile/ })).getAttribute("href")).toBe(`/profile?${sharedQuery}`)
  })
})

/** The browser's own history, which the back arrow reads and MemoryRouter doesn't have. */
describe("the page's back arrow", () => {
  function DevicePage() {
    const [, setParams] = useSearchParams()
    return (
      <Page>
        <button onClick={() => setParams({ range: "7d" }, { replace: true })}>Last 7 days</button>
      </Page>
    )
  }
  const open = (at: string) => {
    window.history.replaceState(null, "", at)
    render(
      <BrowserRouter>
        <Routes>
          <Route path="/hosts" element={<Link to="/devices/aa:bb">a Device</Link>} />
          <Route path="/devices/:mac" element={<DevicePage />} />
        </Routes>
      </BrowserRouter>,
    )
  }
  afterEach(() => window.history.replaceState(null, "", "/"))

  it("still leads to the page above after the time range changes on a page opened directly", async () => {
    const user = userEvent.setup()
    open("/devices/aa:bb")
    expect(screen.getByRole("button", { name: "To Devices" })).toBeTruthy()
    await user.click(screen.getByRole("button", { name: "Last 7 days" }))
    await user.click(screen.getByRole("button", { name: "To Devices" }))
    expect(window.location.pathname + window.location.search).toBe("/hosts?range=7d")
  })

  it("goes back to where the person came from inside Flowmon, also after the time range changes", async () => {
    const user = userEvent.setup()
    open("/hosts")
    await user.click(screen.getByRole("link", { name: "a Device" }))
    await user.click(screen.getByRole("button", { name: "Last 7 days" }))
    await user.click(screen.getByRole("button", { name: "Back" }))
    await waitFor(() => expect(window.location.pathname).toBe("/hosts"))
  })
})

describe("the page's title", () => {
  it("names the page, then the app", async () => {
    renderApp("/")
    await waitFor(() => expect(document.title).toBe("Overview · Flowmon"))
  })

  it("names what a detail page is about, then where it lives", async () => {
    renderApp("/devices/aa:bb")
    await waitFor(() => expect(document.title).toBe("printer-1 · Devices · Flowmon"))
  })

  it("covers the sub-pages, the guides and the pages outside the sidebar", () => {
    expect(documentTitle("/settings/users")).toBe("Users · Settings · Flowmon")
    expect(documentTitle("/settings")).toBe("Settings · Flowmon")
    expect(documentTitle("/notifications/channels")).toBe("Channels · Notifications · Flowmon")
    expect(documentTitle("/guide/mikrotik")).toBe("MikroTik setup guide · Flowmon")
    expect(documentTitle("/guide/classification")).toBe("Classification guide · Sources · Flowmon")
    expect(documentTitle("/profile")).toBe("Profile · Flowmon")
    expect(documentTitle("/remote/198.51.100.7", "198.51.100.7")).toBe("198.51.100.7 · Remote IPs · Flowmon")
    expect(documentTitle("/dns/example.org")).toBe("Domain · DNS · Flowmon")
    expect(documentTitle("/nowhere")).toBe("Page not found · Flowmon")
  })
})

describe("focus after a route change", () => {
  it("is left alone on the first load", async () => {
    renderApp("/hosts")
    await screen.findByRole("navigation", { name: "Main" })
    expect(document.activeElement).toBe(document.body)
  })

  it("moves to the new page's heading", async () => {
    const user = userEvent.setup()
    renderApp("/")
    await user.click(await screen.findByRole("link", { name: "to Devices" }))
    await waitFor(() => expect(document.activeElement).toBe(h1()))
    expect(h1().textContent).toBe("Devices")
  })

  it("moves to the heading of a page an old address redirects to", async () => {
    const user = userEvent.setup()
    renderApp("/")
    await user.click(await screen.findByRole("link", { name: "an old address" }))
    await waitFor(() => expect(document.activeElement).toBe(h1()))
    expect(h1().textContent).toBe("Devices")
  })

  it("stays where it is when only the query string or the anchor changes", async () => {
    const user = userEvent.setup()
    renderApp("/hosts")
    for (const name of ["same page, another range", "same page, an anchor"]) {
      const link = await screen.findByRole("link", { name })
      await user.click(link)
      expect(document.activeElement).toBe(link)
    }
  })

  it("stays where it is when a redirect replaces the address of a page already open", async () => {
    const user = userEvent.setup()
    renderApp("/")
    const replace = await screen.findByRole("button", { name: "replace" })
    await user.click(replace)
    await waitFor(() => expect(h1().textContent).toBe("Devices"))
    expect(document.activeElement).not.toBe(h1())
  })

  it("stays on a tab or sub-page link that is still there after the change", async () => {
    const user = userEvent.setup()
    renderApp("/settings/stores")
    const retention = await screen.findByRole("link", { name: "Retention" })
    await user.click(retention)
    await waitFor(() => expect(location.pathname).toBeDefined())
    expect(await screen.findByRole("link", { name: "Retention" })).toBe(retention)
    expect(document.activeElement).toBe(retention)
  })

  it("moves to the heading from a sidebar link, without scrolling to it", async () => {
    const user = userEvent.setup()
    const focus = vi.spyOn(HTMLElement.prototype, "focus")
    renderApp("/settings/stores")
    await user.click(await screen.findByRole("link", { name: "Devices" }))
    await waitFor(() => expect(document.activeElement).toBe(h1()))
    expect(focus).toHaveBeenCalledWith({ preventScroll: true })
    focus.mockRestore()
  })

  it("leaves focus and scroll to the page when the link names an anchor", async () => {
    const user = userEvent.setup()
    renderApp("/")
    await user.click(await screen.findByRole("link", { name: "a row on another page" }))
    await waitFor(() => expect(h1().textContent).toBe("Devices"))
    expect(document.activeElement).not.toBe(h1())
  })
})
