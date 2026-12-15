// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { Link, MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import type { CollectorStatus, DataSource, ExporterStatus, SourceKind } from "@/lib/api"
import { SourcesPage } from "./sources-page"

const field = (key: string, label: string) => ({ key, label, type: "text" as const })
const kind = (name: string, title: string, category: SourceKind["category"]): SourceKind => ({
  name,
  title,
  category,
  description: `${title} description.`,
  fields: [field("address", "Address")],
})
const kinds = [
  kind("adguard", "AdGuard Home", "enrichment"),
  kind("snmp", "SNMP device", "enrichment"),
  kind("syslog", "Syslog", "logs"),
]

const now = Date.now()
const ago = (seconds: number) => new Date(now - seconds * 1000).toISOString()
const source = (id: string, k: string, name: string, state: DataSource["health"]["state"]): DataSource => ({
  id,
  kind: k,
  name,
  enabled: true,
  settings: { address: "192.0.2.10" },
  created: ago(9999),
  secretsSet: [],
  locked: false,
  health: { state, since: ago(600), lastSuccess: ago(state === "failing" ? 42 * 60 + 18 : 5) },
})
const exporter = (approval: ExporterStatus["approval"]) =>
  ({
    address: "198.51.100.1",
    approval,
    seen: true,
    name: "",
    role: "edge",
    classificationMode: approval === "approved" ? "interface" : "",
    lastSeen: ago(5),
    lastSource: "198.51.100.1",
    observationDomains: [],
    deviations: [],
    templates: [],
    templateCount: 0,
    findings: [],
    timing: null,
    sampling: null,
    subnets: [],
    samplingRate: 0,
    multiplePoints: false,
    pendingDroppedRecords: 0,
    ignoredDatagrams: 0,
    datagrams: 0,
    bytes: 0,
    messages: 0,
    records: 0,
  }) as unknown as ExporterStatus
const collector = (exporters: ExporterStatus[]): CollectorStatus => ({
  listeners: [],
  started: ago(99999),
  droppedOverExporterLimit: 0,
  maxExporters: 64,
  droppedOverPendingLimit: 0,
  maxPending: 16,
  droppedNewExporterRate: 0,
  exporters,
})

function renderPage(url: string, sources: DataSource[], exporters: ExporterStatus[] = [exporter("approved")]) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["sources"], { kinds, sources })
  client.setQueryData(["exporters"], collector(exporters))
  client.setQueryData(["session"], { username: "test", permissions: ["sources:write", "exporters:write"] })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[url]}>
        <nav>
          <Link to="/sources?syslog=s1&exporter=198.51.100.1">filter</Link>
          <Link to="/sources#kind-adguard">again</Link>
        </nav>
        <SourcesPage />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

/** The row a name belongs to: closed rows hide their content, so its trigger says whether it is open. */
const trigger = (name: RegExp) => screen.getByRole("button", { name })
const isOpen = (name: RegExp) => trigger(name).getAttribute("aria-expanded") === "true"

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("offline"))))
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  Element.prototype.scrollIntoView = vi.fn()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("Sources page rows", () => {
  const healthy = [source("a1", "adguard", "AdGuard primary", "ok"), source("s1", "syslog", "Routers", "ok")]

  it("shows every row closed when all is well", () => {
    renderPage("/sources", healthy)
    for (const name of [/^Exporters/, /^AdGuard Home/, /^SNMP devices/, /^Syslog/]) expect(isOpen(name)).toBe(false)
  })

  it("summarises the page and each kind", () => {
    renderPage("/sources", [...healthy, source("s2", "syslog", "NAS", "failing")])
    expect(screen.getByText("1 failing", { exact: true })).toBeTruthy()
    expect(within(trigger(/^Syslog/)).getByText("1 failing · 1 collecting")).toBeTruthy()
    expect(within(trigger(/^SNMP devices/)).getByText("None yet")).toBeTruthy()
  })

  it("opens a kind by itself when one of its sources fails", () => {
    renderPage("/sources", [...healthy, source("s2", "syslog", "NAS", "failing")])
    expect(isOpen(/^Syslog/)).toBe(true)
    expect(isOpen(/^AdGuard Home/)).toBe(false)
    expect(screen.getByText("No lines for 42 min")).toBeTruthy()
  })

  it("opens Exporters by itself while one waits for approval", () => {
    renderPage("/sources", healthy, [exporter("pending")])
    expect(isOpen(/^Exporters/)).toBe(true)
  })

  it("lets a person close a row that opened by itself", async () => {
    renderPage("/sources", [source("s2", "syslog", "NAS", "failing")])
    await userEvent.click(trigger(/^Syslog/))
    expect(isOpen(/^Syslog/)).toBe(false)
  })

  it("opens the row a #kind link points at, and scrolls to it", () => {
    renderPage("/sources#kind-adguard", healthy)
    expect(isOpen(/^AdGuard Home/)).toBe(true)
    expect(isOpen(/^Syslog/)).toBe(false)
    expect(Element.prototype.scrollIntoView).toHaveBeenCalled()
  })

  it("opens Exporters for a link to one Exporter, and that Exporter's row", () => {
    renderPage("/sources#exporter-198.51.100.1", healthy)
    expect(isOpen(/^Exporters/)).toBe(true)
    expect(isOpen(/^198\.51\.100\.1/)).toBe(true)
  })

  it("opens the source a ?kind=id link picks, with its form", () => {
    renderPage("/sources?syslog=s1#kind-syslog", healthy)
    expect(isOpen(/^Syslog/)).toBe(true)
    expect(isOpen(/^Routers/)).toBe(true)
    expect(screen.getByRole("button", { name: "Save" })).toBeTruthy()
  })

  it("adds from a closed row: + Add opens it with the new form, without a click on the row", async () => {
    renderPage("/sources", healthy)
    expect(isOpen(/^SNMP devices/)).toBe(false)
    await userEvent.click(screen.getByRole("button", { name: "Add SNMP device" }))
    expect(isOpen(/^SNMP devices/)).toBe(true)
    expect(screen.getByText("New SNMP device")).toBeTruthy()
  })

  it("adds again to a row that was closed by hand", async () => {
    renderPage("/sources", healthy)
    await userEvent.click(screen.getByRole("button", { name: "Add Syslog" }))
    await userEvent.click(trigger(/^Syslog/))
    expect(isOpen(/^Syslog/)).toBe(false)
    await userEvent.click(screen.getByRole("button", { name: "Add Syslog" }))
    expect(isOpen(/^Syslog/)).toBe(true)
  })

  it("toggles with the keyboard and announces the state", async () => {
    renderPage("/sources", healthy)
    const button = trigger(/^AdGuard Home/)
    button.focus()
    await userEvent.keyboard("{Enter}")
    expect(button.getAttribute("aria-expanded")).toBe("true")
    await userEvent.keyboard(" ")
    expect(button.getAttribute("aria-expanded")).toBe("false")
  })

  it("keeps the action out of the row's toggle", async () => {
    renderPage("/sources", healthy)
    await userEvent.click(screen.getByRole("button", { name: "Add AdGuard Home" }))
    // One click on + Add opens the row once; it must not also toggle it shut.
    expect(isOpen(/^AdGuard Home/)).toBe(true)
  })

  it("keeps a row closed that was closed by hand when another row's Add is clicked", async () => {
    renderPage("/sources", healthy)
    await userEvent.click(screen.getByRole("button", { name: "Add Syslog" }))
    expect(isOpen(/^Syslog/)).toBe(true)
    await userEvent.click(trigger(/^Syslog/))
    await userEvent.click(screen.getByRole("button", { name: "Add AdGuard Home" }))
    expect(isOpen(/^AdGuard Home/)).toBe(true)
    expect(isOpen(/^Syslog/)).toBe(false)
    expect(screen.getAllByText(/^New /)).toHaveLength(1)
  })

  it("keeps a picked row closed through a navigation that doesn't point at it", async () => {
    renderPage("/sources?syslog=s1", healthy)
    expect(isOpen(/^Syslog/)).toBe(true)
    await userEvent.click(trigger(/^Syslog/))
    expect(isOpen(/^Syslog/)).toBe(false)
    await userEvent.click(screen.getByRole("link", { name: "filter" }))
    expect(isOpen(/^Syslog/)).toBe(false)
  })

  it("reopens and scrolls again when the same hash is followed again", async () => {
    renderPage("/sources#kind-adguard", healthy)
    await userEvent.click(trigger(/^AdGuard Home/))
    expect(isOpen(/^AdGuard Home/)).toBe(false)
    vi.mocked(Element.prototype.scrollIntoView).mockClear()
    await userEvent.click(screen.getByRole("link", { name: "again" }))
    expect(isOpen(/^AdGuard Home/)).toBe(true)
    expect(Element.prototype.scrollIntoView).toHaveBeenCalled()
  })

  it("keeps what was typed in the add form while the row is closed", async () => {
    renderPage("/sources", healthy)
    await userEvent.click(screen.getByRole("button", { name: "Add Syslog" }))
    const name = screen.getByLabelText("Name")
    await userEvent.clear(name)
    await userEvent.type(name, "Core router")
    await userEvent.click(trigger(/^Syslog/))
    expect(isOpen(/^Syslog/)).toBe(false)
    await userEvent.click(trigger(/^Syslog/))
    expect((screen.getByLabelText("Name") as HTMLInputElement).value).toBe("Core router")
  })

  it("names a row by its title alone", () => {
    renderPage("/sources", healthy)
    expect(screen.getByRole("button", { name: "Syslog" })).toBeTruthy()
  })
})
