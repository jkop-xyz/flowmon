// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { useState, type ReactNode } from "react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AppSidebar } from "@/components/app-sidebar"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { ApproveStep, ExporterActions } from "@/components/exporter-approval"
import { StatusBanners } from "@/components/status-banners"
import { useConfirm } from "@/hooks/use-confirm"
import { SidebarProvider } from "@/components/ui/sidebar"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { DataSource, ExporterStatus } from "@/lib/api"
import type { Permission } from "@/lib/auth"
import { stubViewport } from "@/test/viewport"

const exporter = (address: string, approval: ExporterStatus["approval"], name = "") =>
  ({ address, approval, name, role: "edge", classificationMode: "address", pendingDroppedRecords: 0, seen: true, lastSeen: new Date().toISOString() }) as ExporterStatus

function renderWith(ui: ReactNode, { exporters = [] as ExporterStatus[], sources = [] as DataSource[], permissions = ["read", "exporters:write"] as Permission[], at = "/sources", channels = [] as unknown[] } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["exporters"], { now: new Date().toISOString(), exporters })
  client.setQueryData(["sources"], { kinds: [], sources })
  client.setQueryData(["status"], {})
  client.setQueryData(["notification-channels"], channels)
  client.setQueryData(["session"], { username: "test", permissions })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>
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
  // A desktop under 1280 px: the sidebar is the icon rail.
  stubViewport(1024)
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
    expect(screen.getByRole("link", { name: "Review" }).getAttribute("href")).toBe("/sources/exporters/198.51.100.1")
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

  it("puts failing Channels on Notifications, and leaves them off Sources", () => {
    const failing = { id: "g", name: "Gotify", enabled: true, lastTest: { ok: false, message: "down", at: new Date().toISOString() } }
    sidebar({ exporters: [exporter("198.51.100.1", "approved")], channels: [failing, { ...failing, id: "h", enabled: false }] })
    expect(screen.getByLabelText("1 failing Channel").textContent).toBe("1")
    expect(screen.queryByLabelText(/thing needs attention/)).toBeNull()
  })
})

describe("waiting router banner on the Overview", () => {
  it("is left to the Needs attention block", () => {
    renderWith(<StatusBanners />, { exporters: [exporter("198.51.100.1", "pending")], at: "/" })
    expect(screen.queryByText(/is waiting for approval/)).toBeNull()
  })
})

describe("waiting router banner on the other pages", () => {
  it.each(["/logs", "/flows", "/settings", "/activity", "/sources/exporters/198.51.100.1"])("is left to the sidebar's Sources badge on %s", (at) => {
    renderWith(<StatusBanners />, { exporters: [exporter("198.51.100.1", "pending")], at })
    expect(screen.queryByText(/is waiting for approval/)).toBeNull()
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

describe("the Approve step", () => {
  it("picks By interface once the Templates carry interfaces", async () => {
    const bare: ExporterStatus = { ...exporter("198.51.100.1", "pending", "edge-router"), templates: [] }
    const withInterfaces = { ...bare, templates: [{ options: false, findings: [] }] } as unknown as ExporterStatus
    function TemplatesArrive() {
      const [current, setCurrent] = useState(bare)
      return (
        <>
          <button onClick={() => setCurrent(withInterfaces)}>arrive</button>
          <ApproveStep exporter={current} />
        </>
      )
    }
    renderWith(<TemplatesArrive />)
    expect(screen.getByRole("radio", { name: /By address/ }).getAttribute("aria-checked")).toBe("true")
    await userEvent.click(screen.getByRole("button", { name: "arrive" }))
    expect(screen.getByRole("radio", { name: /By interface/ }).getAttribute("aria-checked")).toBe("true")
  })
})

describe("Ignore text", () => {
  it("tells the truth about a waiting Exporter: nothing saved, approve or forget to take it back", async () => {
    renderWith(<ApproveStep exporter={{ ...exporter("198.51.100.1", "pending", "edge-router"), templates: [] }} />)
    await userEvent.click(screen.getByRole("button", { name: "Ignore" }))
    const dialog = screen.getByRole("alertdialog", { name: "Ignore edge-router?" })
    expect(dialog.textContent).toMatch(/drops everything edge-router sends without decoding/)
    expect(dialog.textContent).toMatch(/settings you filled in above aren't saved/)
    expect(dialog.textContent).toMatch(/Approve or Forget it later/)
    expect(dialog.textContent).not.toMatch(/brings it back as it was/)
  })

  it("promises Receive again only for an approved Exporter", async () => {
    renderWith(<ExporterActions exporter={exporter("198.51.100.1", "approved", "edge-router")} />)
    await userEvent.click(screen.getByRole("button", { name: "Exporter actions" }))
    await userEvent.click(screen.getByRole("menuitem", { name: "Ignore this Exporter" }))
    expect(screen.getByRole("alertdialog").textContent).toMatch(/Receive again.*brings it back as it was/)
  })
})

describe("confirm dialog behaviour", () => {
  const open = async () => {
    renderWith(<ExporterActions exporter={exporter("198.51.100.1", "approved", "edge-router")} />)
    const trigger = screen.getByRole("button", { name: "Exporter actions" })
    await userEvent.click(trigger)
    await userEvent.click(screen.getByRole("menuitem", { name: "Ignore this Exporter" }))
    return trigger
  }

  it("returns focus to the Actions trigger after Cancel", async () => {
    const trigger = await open()
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }))
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull())
    expect(document.activeElement).toBe(trigger)
  })

  it("returns focus to the Actions trigger after confirming", async () => {
    const trigger = await open()
    await userEvent.click(screen.getByRole("button", { name: "Ignore edge-router" }))
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull())
    expect(document.activeElement).toBe(trigger)
  })

  it("resolves the first question false when a second one replaces it", async () => {
    const answers: boolean[] = []
    function Asker() {
      const confirm = useConfirm()
      const ask = (title: string) => void confirm({ title, body: title, confirmLabel: "Yes" }).then((ok) => answers.push(ok))
      return (
        <button
          onClick={() => {
            ask("First?")
            ask("Second?")
          }}
        >
          ask
        </button>
      )
    }
    renderWith(<Asker />)
    await userEvent.click(screen.getByRole("button", { name: "ask" }))
    await waitFor(() => expect(answers).toEqual([false]))
    expect(screen.getByRole("alertdialog", { name: "Second?" })).toBeTruthy()
  })
})

describe("menu failures", () => {
  it("shows the error next to the menu when Receive again fails", async () => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ error: "disk full" }), { status: 500 }))
    renderWith(<ExporterActions exporter={exporter("198.51.100.1", "ignored", "edge-router")} />)
    await userEvent.click(screen.getByRole("button", { name: "Exporter actions" }))
    await userEvent.click(screen.getByRole("menuitem", { name: "Receive again" }))
    expect((await screen.findByText(/disk full|500|error/i)).textContent).toMatch(/disk full|500|error/i)
  })
})
