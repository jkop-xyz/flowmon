// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AppSidebar } from "@/components/app-sidebar"
import { RedirectTo } from "@/components/redirect-to"
import { SidebarProvider, SidebarTrigger } from "@/components/ui/sidebar"
import { TooltipProvider } from "@/components/ui/tooltip"
import { useSidebarOpen } from "@/hooks/use-sidebar-open"
import type { ExporterStatus } from "@/lib/api"
import type { Permission } from "@/lib/auth"
import { redirects } from "@/lib/redirects"
import { DESKTOP, stubViewport } from "@/test/viewport"

const viewer: Permission[] = ["read", "preferences:write"]
const operator: Permission[] = [...viewer, "labels:write", "notifications:mute", "rules:write", "logs:read"]
const admin: Permission[] = [...operator, "system:logs", "channels:write", "exporters:write", "sources:write", "settings:write", "backup", "users:admin"]

const waiting = { address: "198.51.100.1", approval: "pending", name: "", role: "edge", classificationMode: "address", pendingDroppedRecords: 0, seen: true, lastSeen: new Date().toISOString() } as ExporterStatus

/** Shows the sidebar as the layout does: its open state comes from the stored choice or the window. */
function Shell() {
  const sidebar = useSidebarOpen()
  return (
    <SidebarProvider {...sidebar}>
      <AppSidebar />
      <SidebarTrigger />
    </SidebarProvider>
  )
}

function renderShell({ permissions = admin, exporters = [] as ExporterStatus[], at = "/" } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["exporters"], { now: new Date().toISOString(), exporters })
  client.setQueryData(["sources"], { kinds: [], sources: [] })
  client.setQueryData(["status"], {})
  client.setQueryData(["notification-channels"], [])
  client.setQueryData(["session"], { username: "test", permissions })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>
        <TooltipProvider>
          <Shell />
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

/** Stubs the window: wide is 1280 px or more; narrow is a desktop under that, where the sidebar is the icon rail. */
const windowIs = (wide: boolean) => stubViewport(wide ? DESKTOP : 1024)

const sidebar = () => document.querySelector<HTMLElement>("[data-slot=sidebar]")!

/** The items of each group, in order. */
function groups() {
  return Object.fromEntries(
    [...document.querySelectorAll("[data-slot=sidebar-group]")].map((g) => [
      g.querySelector("[data-slot=sidebar-group-label]")!.textContent,
      [...g.querySelectorAll("[data-sidebar=menu-button]")].map((b) => b.textContent!.trim()),
    ]),
  )
}

beforeEach(() => {
  localStorage.clear()
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("{}", { status: 200 })))
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("the sidebar's items", () => {
  beforeEach(() => windowIs(true))

  it("puts Activity in Monitor and Setup guides in Manage, with no System logs item, for an Admin", () => {
    renderShell({ permissions: admin })
    expect(groups()).toEqual({
      Monitor: ["Overview", "Activity", "Devices", "Remote IPs", "DNS", "Flow Explorer", "Logs"],
      Manage: ["Sources", "Notifications", "Settings", "Setup guides"],
    })
  })

  it("leaves Logs out for a Viewer, who keeps Activity and Setup guides", () => {
    renderShell({ permissions: viewer })
    expect(groups()).toEqual({
      Monitor: ["Overview", "Activity", "Devices", "Remote IPs", "DNS", "Flow Explorer"],
      Manage: ["Sources", "Notifications", "Settings", "Setup guides"],
    })
  })

  it("shows an Operator what an Admin sees, since System logs moved into Settings", () => {
    renderShell({ permissions: operator })
    expect(groups()).toEqual({
      Monitor: ["Overview", "Activity", "Devices", "Remote IPs", "DNS", "Flow Explorer", "Logs"],
      Manage: ["Sources", "Notifications", "Settings", "Setup guides"],
    })
  })

  it("links Activity, Notifications and Setup guides to their pages", () => {
    renderShell()
    const href = (name: string) => screen.getByRole("link", { name }).getAttribute("href")
    expect(href("Activity")).toBe("/activity")
    expect(href("Notifications")).toBe("/notifications")
    expect(href("Setup guides")).toBe("/guide/mikrotik")
  })

  it("marks Setup guides current on the guide and Activity on /activity", () => {
    renderShell({ at: "/guide/mikrotik" })
    expect(screen.getByRole("link", { name: "Setup guides" }).getAttribute("data-active")).toBe("true")
    cleanup()
    renderShell({ at: "/activity" })
    expect(screen.getByRole("link", { name: "Activity" }).getAttribute("data-active")).toBe("true")
  })
})

describe("the icon rail", () => {
  it("starts open on a wide window and as the rail on a narrow one", () => {
    windowIs(true)
    renderShell()
    expect(sidebar().getAttribute("data-state")).toBe("expanded")
    cleanup()
    windowIs(false)
    renderShell()
    expect(sidebar().getAttribute("data-state")).toBe("collapsed")
    expect(sidebar().getAttribute("data-collapsible")).toBe("icon")
  })

  it("keeps the person's choice over the window, and stores it when they toggle", async () => {
    windowIs(false)
    renderShell()
    await userEvent.click(screen.getByRole("button", { name: "Toggle Sidebar" }))
    expect(sidebar().getAttribute("data-state")).toBe("expanded")
    expect(localStorage.getItem("flowmon-sidebar-open")).toBe("true")
    cleanup()
    // A new visit on the same narrow window: the stored choice wins over the rail.
    renderShell()
    expect(sidebar().getAttribute("data-state")).toBe("expanded")
    cleanup()
    // And the other way round: closed by hand on a wide window stays closed.
    localStorage.setItem("flowmon-sidebar-open", "false")
    windowIs(true)
    renderShell()
    expect(sidebar().getAttribute("data-state")).toBe("collapsed")
  })

  it("names every item in the rail, so an icon alone is never all there is", () => {
    windowIs(false)
    renderShell()
    for (const name of ["Overview", "Activity", "Logs", "Sources", "Notifications", "Settings", "Setup guides"]) {
      expect(screen.getByRole("link", { name })).toBeTruthy()
    }
  })

  it("keeps the badge and its name on the icon in the rail", () => {
    windowIs(false)
    renderShell({ exporters: [waiting] })
    expect(sidebar().getAttribute("data-state")).toBe("collapsed")
    const badge = screen.getByRole("img", { name: "1 thing needs attention" })
    expect(badge.textContent).toBe("1")
    // The rail's own classes show it; the full sidebar's `hidden` for the rail is overridden.
    expect(badge.className).toContain("group-data-[collapsible=icon]:flex")
    expect(badge.className).not.toContain("group-data-[collapsible=icon]:hidden")
    // It belongs to the Sources item, beside its link.
    const item = within(badge.closest("[data-slot=sidebar-menu-item]") as HTMLElement)
    expect(item.getByRole("link", { name: "Sources" })).toBeTruthy()
  })
})

describe("old addresses", () => {
  const at = (url: string) => {
    function Where() {
      const { pathname, search, hash } = useLocation()
      return <p data-testid="where">{pathname + search + hash}</p>
    }
    render(
      <MemoryRouter initialEntries={[url]}>
        <Routes>
          {redirects.map((r) => (
            <Route key={r.from} path={r.from} element={<RedirectTo />} />
          ))}
          <Route path="*" element={<Where />} />
        </Routes>
      </MemoryRouter>,
    )
    return screen.getByTestId("where").textContent
  }

  it("sends /notifications/activity to /activity with its query and anchor", () => {
    expect(at("/notifications/activity?kind=bypass&range=24h#e-1")).toBe("/activity?kind=bypass&range=24h#e-1")
  })

  it("sends /system-logs to Diagnostics with its query and anchor", () => {
    expect(at("/system-logs?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z&q=collector#log-level")).toBe(
      "/settings/diagnostics?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z&q=collector#log-level",
    )
  })
})
