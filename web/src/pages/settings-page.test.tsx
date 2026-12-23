// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { pageWidth } from "@/components/page"
import { RedirectTo } from "@/components/redirect-to"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { Permission } from "@/lib/auth"
import { redirects } from "@/lib/redirects"
import { SettingsPage } from "@/pages/settings-page"

const admin: Permission[] = ["read", "labels:write", "settings:write", "backup", "users:admin", "system:logs"]
const viewer: Permission[] = ["read"]

const retention = (days: number) => ({ seconds: days * 86400, locked: false, env: "" })
const settings = {
  publicUrl: { value: "", locked: false, env: "FLOWMON_PUBLIC_URL" },
  learningDays: 7,
  line: { downBps: 0, upBps: 0 },
  localNetworks: { value: ["10.0.0.0/8", "172.16.0.0/12", "192.0.2.0/24"], defaults: [], locked: false, env: "" },
  retention: { raw: retention(7), minute: retention(30), hour: retention(90), dns: retention(7), logs: retention(14) },
  minRetentionDays: 1,
  maxRetentionDays: 3650,
}
const geoip = {
  downloadsEnabled: true,
  maxMindConfigured: false,
  locks: { download: false, maxMind: false },
  downloading: false,
  dir: "geoip",
  databases: [],
  warnings: [],
}
const sso = {
  issuer: "https://id.example.net/app",
  clientId: "",
  clientSecretSet: false,
  scopes: [],
  groupsClaim: "",
  adminGroup: "",
  operatorGroup: "",
  viewerGroup: "",
  createUsers: false,
  buttonLabel: "",
  redirectUrl: "",
  locked: false,
  env: "",
}
const users = { users: [{ username: "ann" }, { username: "maria" }, { username: "sam" }] }

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(() => new Promise(() => {})),
  )
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
  Element.prototype.scrollIntoView = vi.fn()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function Where() {
  const { pathname, hash } = useLocation()
  return <output aria-label="where">{pathname + hash}</output>
}

function renderAt(path: string, permissions = admin, lastAudit: unknown = null) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  client.setQueryData(["session"], { username: "ann", permissions })
  client.setQueryData(["settings"], settings)
  client.setQueryData(["geoip"], geoip)
  client.setQueryData(["sso-settings"], sso)
  client.setQueryData(["users"], users)
  client.setQueryData(["audit", "last-change"], lastAudit)
  client.setQueryData(["user-service-names"], { names: [] })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <TooltipProvider>
          <ConfirmProvider>
            <Routes>
              {redirects.map((r) => (
                <Route key={r.from} path={r.from} element={<RedirectTo />} />
              ))}
              <Route path="/settings" element={<SettingsPage />} />
              <Route path="/settings/:page" element={<p>A page of its own</p>} />
            </Routes>
            <Where />
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const row = (name: string) => screen.getByRole("button", { name })

/** Every old Settings address that became a row, and that row's title. */
const oldPaths = redirects.filter((r) => r.to({}, new URLSearchParams()).startsWith("/settings#")).map((r) => r.from)
const rowTitles: Record<string, string> = {
  "local-networks": "Local Networks",
  "internet-line": "Internet line",
  "public-url": "Public URL",
  "service-names": "Service names",
  geoip: "Databases",
  retention: "Retention",
  "flow-store": "Flow Store",
  sso: "Single sign-on",
}

describe("the Settings page", () => {
  it("is as wide as every other page and the banners above it, not a narrow column", () => {
    renderAt("/settings")
    const column = screen.getByRole("heading", { level: 1 }).closest(".mx-auto")!
    expect(column.className).toContain(pageWidth)
    expect(column.className).not.toMatch(/max-w-(3xl|4xl)/)
  })

  it("shows each setting closed with its current value", () => {
    renderAt("/settings")
    for (const name of ["Local Networks", "Public URL", "Retention", "Single sign-on"])
      expect(row(name).getAttribute("aria-expanded")).toBe("false")
    expect(screen.getByText("3 ranges")).toBeTruthy()
    expect(within(row("Public URL").closest("[data-slot=collapsible]")!).getByText("Not set")).toBeTruthy()
    expect(screen.getByText("Raw Flows 7 d · Logs 14 d")).toBeTruthy()
    expect(screen.getByText("id.example.net")).toBeTruthy()
    expect(screen.getByText("None of your own")).toBeTruthy()
  })

  it("puts its rows' headings under the group headings", () => {
    renderAt("/settings")
    // A row's heading is named by its title alone (aria-labelledby), not by the summary beside it.
    const name = (h: HTMLElement) =>
      document.getElementById(h.getAttribute("aria-labelledby") ?? "")?.textContent ?? h.textContent
    const outline = screen.getAllByRole("heading").map((h) => `${h.tagName} ${name(h)}`)
    expect(outline.slice(0, 4)).toEqual(["H1 Settings", "H2 Network", "H3 Local Networks", "H3 Internet line"])
    expect(outline).toContain("H2 Access")
    expect(outline).toContain("H3 Users")
  })

  it("links Users, the Audit log and Diagnostics to their pages, with a summary", async () => {
    renderAt("/settings")
    expect(screen.getByText("3 users")).toBeTruthy()
    expect(screen.getByText("Nothing recorded yet")).toBeTruthy()
    expect(screen.getByRole("link", { name: "Diagnostics" }).getAttribute("href")).toBe("/settings/diagnostics")
    await userEvent.click(screen.getByRole("link", { name: "Users" }))
    expect(screen.getByLabelText("where").textContent).toBe("/settings/users")
    expect(screen.getByText("A page of its own")).toBeTruthy()
  })

  it("says when something last changed, from the server's list of changes", () => {
    renderAt("/settings", admin, { id: "1", at: new Date().toISOString(), username: "ann", clientIp: "192.0.2.9", action: "users:admin create", outcome: "ok" })
    const audit = screen.getByRole("link", { name: "Audit log" }).closest("div")!
    expect(audit.textContent).toMatch(/Last change/)
  })

  it("shows a Viewer the values with no way to change them and no Access or System", () => {
    renderAt("/settings", viewer)
    expect(screen.getByText("3 ranges")).toBeTruthy()
    expect(screen.queryByRole("button", { name: /^Add/ })).toBeNull()
    expect(screen.queryByRole("switch")).toBeNull()
    expect(screen.queryByRole("link", { name: "Download a backup" })).toBeNull()
    expect(screen.queryByRole("heading", { name: "Access" })).toBeNull()
    expect(screen.queryByRole("heading", { name: "System" })).toBeNull()
  })

  it("disables a Viewer's form inside an opened row", async () => {
    renderAt("/settings#local-networks", viewer)
    await waitFor(() => expect(row("Local Networks").getAttribute("aria-expanded")).toBe("true"))
    const inputs = screen.getAllByRole("textbox")
    expect(inputs.length).toBeGreaterThan(0)
    for (const input of inputs) expect(input.matches(":disabled")).toBe(true)
  })

  it("writes an opened row's anchor, which reopens it after a reload, and clears it as it closes", async () => {
    renderAt("/settings")
    await userEvent.click(row("Retention"))
    expect(screen.getByLabelText("where").textContent).toBe("/settings#retention")
    cleanup()
    renderAt("/settings#retention")
    await waitFor(() => expect(document.activeElement).toBe(row("Retention")))
    expect(row("Retention").getAttribute("aria-expanded")).toBe("true")
    await userEvent.click(row("Retention"))
    expect(screen.getByLabelText("where").textContent).toBe("/settings")
  })

  it.each(oldPaths)("opens %s's row, scrolls to it and focuses its heading", async (from) => {
    renderAt(from)
    const id = redirects
      .find((r) => r.from === from)!
      .to({}, new URLSearchParams())
      .split("#")[1]
    const trigger = row(rowTitles[id])
    await waitFor(() => expect(document.activeElement).toBe(trigger))
    expect(screen.getByLabelText("where").textContent).toBe(`/settings#${id}`)
    expect(trigger.getAttribute("aria-expanded")).toBe("true")
    expect(Element.prototype.scrollIntoView).toHaveBeenCalled()
  })

  it("shows the redirect URL of single sign-on once the Public URL is saved, and keeps what is typed there", async () => {
    renderAt("/settings")
    let publicUrl = ""
    vi.mocked(fetch).mockImplementation(async (url, init) => {
      if (url === "/api/settings" && init?.method === "PUT") {
        publicUrl = JSON.parse(String(init.body)).publicUrl
        return new Response(JSON.stringify({ ...settings, publicUrl: { ...settings.publicUrl, value: publicUrl } }))
      }
      if (url === "/api/settings/sso") return new Response(JSON.stringify({ ...sso, redirectUrl: publicUrl && `${publicUrl}/api/auth/oidc/callback` }))
      return new Promise(() => {})
    })
    await userEvent.click(row("Single sign-on"))
    expect(screen.getByText(/^Set the Public URL first/)).toBeTruthy()
    await userEvent.type(screen.getByLabelText("Client ID"), "flowmon")

    await userEvent.click(row("Public URL"))
    const address = screen.getByPlaceholderText("e.g. https://flowmon.example.net")
    await userEvent.type(address, "https://flowmon.example.org")
    await userEvent.click(within(address.closest("form")!).getByRole("button", { name: "Save" }))
    expect(await screen.findByText("https://flowmon.example.org/api/auth/oidc/callback")).toBeTruthy()
    expect(screen.getByLabelText<HTMLInputElement>("Client ID").value).toBe("flowmon")
  })
})
