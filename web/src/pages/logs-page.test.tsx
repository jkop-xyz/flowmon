// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { TooltipProvider } from "@/components/ui/tooltip"
import type { Permission } from "@/lib/auth"
import { LogsPage } from "@/pages/logs-page"
import { expectNoInternalIds } from "@/test/no-internal-ids"

const line = {
  time: "2026-12-08T10:00:00Z",
  received: "2026-12-08T10:00:00Z",
  source: "68ad50c30b7d1e7e",
  sender: "192.0.2.5",
  host: "edge",
  app: "sshd",
  severity: 6,
  severityName: "info",
  message: "session opened",
}

const kinds = ["otlp", "journal", "syslog"].map((name) => ({ name, title: name, category: "logs", description: "", fields: [] }))

const fetchMock = vi.fn()
const logRequests = () => fetchMock.mock.calls.map(([url]) => String(url)).filter((u) => u.startsWith("/api/logs?"))

function renderLogs({ permissions, lines, sources, sourceFacets = [] }: { permissions: Permission[]; lines: unknown[]; sources: unknown[]; sourceFacets?: { value: string; count: number }[] }) {
  fetchMock.mockImplementation((url: string) => {
    const body = url.startsWith("/api/logs/facets")
      ? { sources: sourceFacets, hosts: [], apps: [], units: [], containers: [], cutShort: [] }
      : { lines, next: "", scanned: 0, cutShort: [] }
    return Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }))
  })
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["session"], { username: "test", permissions })
  client.setQueryData(["sources"], { kinds, sources })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/logs"]}>
        <TooltipProvider>
          <LogsPage />
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const admin: Permission[] = ["read", "logs:read", "system:logs", "sources:write"]
const syslog = { id: "68ad50c30b7d1e7e", kind: "syslog", name: "Network devices", enabled: true, settings: {}, secretsSet: [], locked: false, health: { state: "healthy" } }

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock.mockReset())
  // Radix's Select, which the filter menus are, needs these in jsdom.
  Element.prototype.scrollIntoView = () => {}
  Element.prototype.hasPointerCapture = () => false
  Element.prototype.releasePointerCapture = () => {}
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("Logs and Flowmon's own lines", () => {
  it("asks for the lines without Flowmon's own by default, and with them once the switch is on", async () => {
    renderLogs({ permissions: admin, lines: [line], sources: [syslog] })
    await screen.findByText("session opened")
    expect(logRequests().length).toBeGreaterThan(0)
    expect(logRequests().every((u) => new URL(u, "http://x").searchParams.getAll("excludeSource").join() === "flowmon")).toBe(true)

    fetchMock.mockClear()
    await userEvent.click(screen.getByRole("switch", { name: "Flowmon's own lines" }))
    await screen.findByText("session opened")
    expect(logRequests().length).toBeGreaterThan(0)
    expect(logRequests().some((u) => new URL(u, "http://x").searchParams.has("excludeSource"))).toBe(false)
  })

  it("offers the switch only to someone who may read Flowmon's own logs", async () => {
    renderLogs({ permissions: ["read", "logs:read"], lines: [line], sources: [syslog] })
    await screen.findByText("session opened")
    expect(screen.queryByRole("switch", { name: "Flowmon's own lines" })).toBeNull()
    expect(logRequests().some((u) => u.includes("excludeSource"))).toBe(false)
  })

  it("no longer points at System logs: it moved into Settings", async () => {
    renderLogs({ permissions: admin, lines: [line], sources: [syslog] })
    await screen.findByText("session opened")
    expect(screen.queryByRole("link", { name: "System logs" })).toBeNull()
  })

  it("names a line's Data Source and never shows its ID", async () => {
    const { container } = renderLogs({ permissions: admin, lines: [line], sources: [syslog] })
    await screen.findByText("session opened")
    await userEvent.click(screen.getByRole("button", { name: "Expand line" }))
    const source = screen.getByRole("link", { name: "Network devices (syslog)" })
    expect(source.getAttribute("href")).toBe(`/sources?syslog=${syslog.id}#kind-syslog`)
    expect(screen.getByRole("button", { name: "Filter on source Network devices (syslog)" })).toBeTruthy()
    expectNoInternalIds(container, [syslog.id])
  })

  it("names the Data Sources in the source filter menu, numbering the deleted ones", async () => {
    const gone = ["00ff00ff00ff00ff", "5e1a3d1cc7027547"]
    renderLogs({
      permissions: admin,
      lines: [line],
      sources: [syslog],
      sourceFacets: [{ value: syslog.id, count: 4 }, ...gone.map((value) => ({ value, count: 2 }))],
    })
    await screen.findByText("session opened")
    await userEvent.click(await screen.findByRole("combobox", { name: "Data Source" }))
    expect(await screen.findByRole("option", { name: /Network devices \(syslog\)/ })).toBeTruthy()
    expect(screen.getByRole("option", { name: /deleted source 1/ })).toBeTruthy()
    expect(screen.getByRole("option", { name: /deleted source 2/ })).toBeTruthy()
    expectNoInternalIds(document.body, [syslog.id, ...gone])
  })

  it("shows an empty state that links to the three log senders on Sources, when only Flowmon's own lines exist", async () => {
    renderLogs({ permissions: admin, lines: [], sources: [] })
    await screen.findByText("No logs yet")
    const href = (name: string) => screen.getByRole("link", { name }).getAttribute("href")
    expect(href("OTLP")).toBe("/sources#kind-otlp")
    expect(href("Journal")).toBe("/sources#kind-journal")
    expect(href("Syslog")).toBe("/sources#kind-syslog")
  })
})
