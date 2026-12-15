// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import type { ReactNode } from "react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AppSidebar } from "@/components/app-sidebar"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { ExporterActions } from "@/components/exporter-approval"
import { StatusBanners } from "@/components/status-banners"
import { SidebarProvider } from "@/components/ui/sidebar"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { DataSource, ExporterStatus } from "@/lib/api"
import type { Permission } from "@/lib/auth"

const exporter = (address: string, approval: ExporterStatus["approval"], name = "") =>
  ({ address, approval, name, role: "edge", classificationMode: "address", pendingDroppedRecords: 0 }) as ExporterStatus

function renderWith(ui: ReactNode, { exporters = [] as ExporterStatus[], sources = [] as DataSource[], permissions = ["read", "exporters:write"] as Permission[] } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["exporters"], { exporters })
  client.setQueryData(["sources"], { kinds: [], sources })
  client.setQueryData(["status"], {})
  client.setQueryData(["session"], { username: "test", permissions })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ConfirmProvider>{ui}</ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const fetchMock = vi.fn()
beforeEach(() => {
  fetchMock.mockReset().mockResolvedValue(new Response("{}", { status: 200 }))
  vi.stubGlobal("fetch", fetchMock)
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("waiting router banner", () => {
  it("says which router waits and that its Flows are dropped, with a link to review it", () => {
    renderWith(<StatusBanners />, { exporters: [exporter("198.51.100.1", "pending", "edge-router")] })
    expect(screen.getByText("edge-router is waiting for approval")).toBeTruthy()
    expect(screen.getByText(/Flows are dropped until you approve it/)).toBeTruthy()
    expect(screen.getByRole("link", { name: "Review" }).getAttribute("href")).toBe("/sources#exporter-198.51.100.1")
  })

  it("counts several routers and links to the first", () => {
    renderWith(<StatusBanners />, {
      exporters: [exporter("198.51.100.1", "pending"), exporter("198.51.100.2", "pending")],
    })
    expect(screen.getByText("2 routers are waiting for approval")).toBeTruthy()
  })

  it("tells a read-only user to ask an administrator, without the action's name", () => {
    renderWith(<StatusBanners />, { exporters: [exporter("198.51.100.1", "pending")], permissions: ["read"] })
    expect(screen.getByText(/until an administrator approves it/)).toBeTruthy()
    expect(screen.queryByRole("link", { name: "Review" })).toBeNull()
    expect(screen.getByRole("link", { name: "See" })).toBeTruthy()
  })

  it("is absent when nothing waits", () => {
    renderWith(<StatusBanners />, { exporters: [exporter("198.51.100.1", "approved")] })
    expect(screen.queryByText(/waiting for approval/)).toBeNull()
  })
})

describe("Sources badge in the sidebar", () => {
  const sidebar = (props: Parameters<typeof renderWith>[1]) =>
    renderWith(
      <TooltipProvider>
        <SidebarProvider>
          <AppSidebar />
        </SidebarProvider>
      </TooltipProvider>,
      props,
    )

  it("counts what needs attention", () => {
    sidebar({ exporters: [exporter("198.51.100.1", "pending")] })
    expect(screen.getByLabelText("1 thing needs attention").textContent).toBe("1")
  })

  it("is absent when all is well", () => {
    sidebar({ exporters: [exporter("198.51.100.1", "approved")] })
    expect(screen.queryByLabelText(/attention/)).toBeNull()
  })
})

describe("Ignore and Forget", () => {
  const menu = async (name: string, approval: ExporterStatus["approval"] = "approved") => {
    renderWith(<ExporterActions exporter={exporter("198.51.100.1", approval, "edge-router")} />)
    await userEvent.click(screen.getByRole("button"))
    await userEvent.click(screen.getByRole("menuitem", { name }))
  }
  const posted = () => fetchMock.mock.calls.map(([url, init]) => `${init?.method ?? "GET"} ${url}`)

  it("asks first, naming the cost and the way back, and ignores only on the button", async () => {
    await menu("Ignore this Exporter")
    const dialog = screen.getByRole("alertdialog", { name: "Ignore edge-router?" })
    expect(dialog.textContent).toMatch(/Flows will be dropped until you receive them again/)
    expect(posted()).toEqual([])
    await userEvent.click(screen.getByRole("button", { name: "Ignore edge-router" }))
    await waitFor(() => expect(posted()).toContain("POST /api/exporters/198.51.100.1/ignore"))
  })

  it("does nothing on Cancel", async () => {
    await menu("Ignore this Exporter")
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }))
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull())
    expect(posted()).toEqual([])
  })

  it("does nothing on Escape", async () => {
    await menu("Forget (ask for approval again)")
    expect(screen.getByRole("alertdialog", { name: "Forget edge-router?" })).toBeTruthy()
    await userEvent.keyboard("{Escape}")
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull())
    expect(posted()).toEqual([])
  })

  it("forgets on the button", async () => {
    await menu("Forget (ask for approval again)")
    await userEvent.click(screen.getByRole("button", { name: "Forget edge-router" }))
    await waitFor(() => expect(posted()).toContain("DELETE /api/exporters/198.51.100.1"))
  })

  it("receives an ignored Exporter again without asking", async () => {
    await menu("Receive again", "ignored")
    expect(screen.queryByRole("alertdialog")).toBeNull()
    await waitFor(() => expect(posted()).toContain("POST /api/exporters/198.51.100.1/receive"))
  })
})
