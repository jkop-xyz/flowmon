// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { Link, MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import type { CollectorStatus, DataSourceWire as DataSource, InterfacesResponse, ExporterStatus, SourceKind } from "@/lib/api"
import { sourcesLink } from "@/lib/sources"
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
  listeners: [
    { address: "0.0.0.0:2055", datagrams: 10, kernelDrops: 0, dropsCounted: true, requestedBuffer: 1 << 20, grantedBuffer: 1 << 20 },
  ],
  now: new Date().toISOString(),
  started: ago(99999),
  droppedOverExporterLimit: 0,
  maxExporters: 64,
  droppedOverPendingLimit: 0,
  maxPending: 16,
  droppedNewExporterRate: 0,
  exporters,
})

function renderPage(
  url: string,
  sources: DataSource[],
  /** null: the Exporters haven't loaded yet. */
  exporters: ExporterStatus[] | null = [exporter("approved")],
  interfaces: InterfacesResponse | undefined = undefined,
  collectorOverride: Partial<CollectorStatus> = {},
  extra: { permissions?: string[]; kinds?: SourceKind[] } = {},
) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  if (interfaces) client.setQueryData(["interfaces", "198.51.100.1"], interfaces)
  client.setQueryData(["sources"], { kinds: extra.kinds ?? kinds, sources })
  if (exporters) client.setQueryData(["exporters"], { ...collector(exporters), ...collectorOverride })
  client.setQueryData(["session"], { username: "test", permissions: extra.permissions ?? ["sources:write", "exporters:write"] })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[url]}>
        <nav>
          <Link to="/sources?syslog=s1&exporter=198.51.100.1">filter</Link>
          <Link to="/sources#kind-adguard">again</Link>
        </nav>
        <ConfirmProvider>
          <SourcesPage />
        </ConfirmProvider>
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
    const header = screen.getByText("1 failing", { exact: true }).closest("p")!
    expect(header.textContent).toContain("1 Exporter")
    expect(header.textContent).toContain("3 Data Sources")
    expect(within(trigger(/^Syslog/)).getByText("1 failing · 1 healthy")).toBeTruthy()
    expect(within(trigger(/^SNMP devices/)).getByText("None yet")).toBeTruthy()
  })

  it("shows a skeleton, not counts, until the Exporters have loaded too", () => {
    renderPage("/sources", healthy, null)
    expect(screen.getByLabelText("Counting sources")).toBeTruthy()
    expect(screen.queryByText("Data Sources")).toBeNull()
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

  it("keeps a row closed by hand closed while its source flaps bad, good, bad", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
    const poll = (state: DataSource["health"]["state"]) =>
      act(() => client.setQueryData(["sources"], { kinds, sources: [source("s2", "syslog", "NAS", state)] }))
    client.setQueryData(["exporters"], collector([exporter("approved")]))
    client.setQueryData(["session"], { username: "test", permissions: [] })
    poll("ok")
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/sources"]}>
          <ConfirmProvider>
            <SourcesPage />
          </ConfirmProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(isOpen(/^Syslog/)).toBe(false)
    poll("failing")
    expect(isOpen(/^Syslog/)).toBe(true)
    await userEvent.click(trigger(/^Syslog/))
    poll("ok")
    poll("failing")
    expect(isOpen(/^Syslog/)).toBe(false)
    // A hand open still works, and the next flap doesn't close it.
    await userEvent.click(trigger(/^Syslog/))
    poll("ok")
    expect(isOpen(/^Syslog/)).toBe(true)
  })

  it("opens the row a #kind link points at, scrolls to it and focuses it", async () => {
    renderPage("/sources#kind-adguard", healthy)
    expect(isOpen(/^AdGuard Home/)).toBe(true)
    expect(isOpen(/^Syslog/)).toBe(false)
    await waitFor(() => expect(Element.prototype.scrollIntoView).toHaveBeenCalled())
    // As Needs attention's "Open" lands here: the focus is on the row, not left on the page.
    expect(document.activeElement?.closest("#kind-adguard")).toBeTruthy()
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
    expect(screen.getByRole("heading", { name: "Add SNMP device" })).toBeTruthy()
  })

  it("fills in the add form from a link, as the Exporter page's SNMP hint does with the router's address", () => {
    renderPage(sourcesLink("snmp", "new", { address: "198.51.100.1" }), healthy)
    expect(isOpen(/^SNMP devices/)).toBe(true)
    const form = screen.getByRole("heading", { name: "Add SNMP device" }).closest("section")!
    expect((within(form).getByLabelText("Address") as HTMLInputElement).value).toBe("198.51.100.1")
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
    expect(screen.getAllByRole("heading", { name: /^Add / })).toHaveLength(1)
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
    await waitFor(() => expect(Element.prototype.scrollIntoView).toHaveBeenCalled())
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

describe("Exporters row", () => {
  const healthy: DataSource[] = []
  const ifaces = (role: string): InterfacesResponse =>
    ({
      classificationMode: "interface",
      hasInterfaceNumbers: true,
      changes: [],
      reprocess: { running: false },
      interfaces: [
        { index: 1, name: "ether1", role, flowsIn: 0, flowsOut: 0 },
        { index: 2, name: "", role: "", flowsIn: 0, flowsOut: 0 },
      ],
    }) as unknown as InterfacesResponse

  it("counts a waiting Exporter in the page header, where it said '0 sources'", () => {
    renderPage("/sources", healthy, [exporter("pending")])
    const header = screen.getByText("0 failing").closest("p")!
    expect(within(header).getByText("1 waiting for approval")).toBeTruthy()
  })

  it("links the failing and waiting counts to their rows, and the link opens and scrolls to the row", async () => {
    renderPage("/sources", [source("s1", "syslog", "Old AP", "failing")], [{ ...exporter("pending"), address: "198.51.100.9" } as ExporterStatus])
    expect(isOpen(/^Syslog/)).toBe(true)
    await userEvent.click(screen.getByRole("button", { name: /^Syslog/ }))
    expect(isOpen(/^Syslog/)).toBe(false)
    expect(screen.getByRole("link", { name: "1 waiting for approval" }).getAttribute("href")).toBe("/sources/exporters/198.51.100.9")
    expect(screen.getByRole("link", { name: "1 failing" }).getAttribute("href")).toBe("/sources?syslog=s1#kind-syslog")
    await userEvent.click(screen.getByRole("link", { name: "1 failing" }))
    expect(isOpen(/^Syslog/)).toBe(true)
    await waitFor(() => expect(Element.prototype.scrollIntoView).toHaveBeenCalled())
  })

  it("shows the Collector as a plain sub-section: its health beside the heading, its details behind a button", async () => {
    renderPage("/sources#exporters", healthy)
    const heading = screen.getByRole("heading", { name: "Collector" })
    expect(within(heading.closest("header")!).getByText("Nothing lost")).toBeTruthy()
    expect(screen.queryByText("Listening on")).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "Details" }))
    expect(screen.getByText("Listening on")).toBeTruthy()
  })

  it("opens the Collector by itself when the kernel drops datagrams", () => {
    const [listener] = collector([]).listeners
    renderPage("/sources#exporters", healthy, [exporter("approved")], undefined, {
      listeners: [{ ...listener, kernelDrops: 7 }],
    })
    expect(screen.getByRole("button", { name: "Details" }).getAttribute("aria-expanded")).toBe("true")
    expect(screen.getByText("Listening on")).toBeTruthy()
  })

  it("opens the Collector by itself when nothing is listening", () => {
    renderPage("/sources#exporters", healthy, [exporter("approved")], undefined, { listeners: [] })
    expect(screen.getByRole("button", { name: "Details" }).getAttribute("aria-expanded")).toBe("true")
    expect(screen.getByText(/no collector addresses are configured/)).toBeTruthy()
  })

  it("marks an approved Exporter that sorts by Interface with none marked WAN", () => {
    renderPage("/sources#exporters", healthy, [exporter("approved")], ifaces(""))
    expect(screen.getByText("No WAN marked")).toBeTruthy()
    expect(screen.getByText("1 without a WAN Interface")).toBeTruthy()
  })

  it("keeps Silent beside No WAN marked, not hidden by it", () => {
    const silent = { ...exporter("approved"), lastSeen: new Date(Date.now() - 20 * 60_000).toISOString() }
    renderPage("/sources#exporters", healthy, [silent], ifaces(""))
    expect(screen.getByText("No WAN marked")).toBeTruthy()
    expect(screen.getByText("Silent")).toBeTruthy()
  })

  it("has no such mark once an Interface is WAN", () => {
    renderPage("/sources#exporters", healthy, [exporter("approved")], ifaces("wan"))
    expect(screen.queryByText("No WAN marked")).toBeNull()
  })

  it("lists a router as one line that links to its page, a waiting one first", () => {
    const other = { ...exporter("approved"), address: "198.51.100.2", name: "core", records: 1234 } as ExporterStatus
    renderPage("/sources#exporters", healthy, [other, { ...exporter("pending"), address: "198.51.100.9" } as ExporterStatus])
    const links = screen.getAllByRole("link", { name: /open its page/ })
    expect(links.map((l) => l.getAttribute("href"))).toEqual(["/sources/exporters/198.51.100.9", "/sources/exporters/198.51.100.2"])
    expect(screen.queryByRole("button", { name: "Approve" })).toBeNull()
    expect(within(links[1].closest("div")!).getByText(/^1\D234\s+Flows$/)).toBeTruthy()
  })

  it("keeps IPv6 colons in a router's link", () => {
    renderPage("/sources#exporters", healthy, [{ ...exporter("approved"), address: "2001:db8::1" } as ExporterStatus])
    expect(screen.getByRole("link", { name: /open its page/ }).getAttribute("href")).toBe("/sources/exporters/2001:db8::1")
  })

  it("offers Set up a router with the port, and the guide", async () => {
    renderPage("/sources#exporters", healthy, [])
    await userEvent.click(screen.getByRole("button", { name: "Set up a router" }))
    // The listener is on every address, so only the port is certain; the page's own host is no fact.
    expect(screen.getByText(/this machine's address on your network/)).toBeTruthy()
    expect(screen.getByText("2055")).toBeTruthy()
    expect(screen.getByText(/Behind a reverse proxy, the router needs the collector machine's own address/)).toBeTruthy()
    expect(screen.getByRole("link", { name: "Open the MikroTik setup guide" }).getAttribute("href")).toBe("/guide/mikrotik")
  })

  it("gives the address to copy when the listener names one", async () => {
    const writeText = vi.fn(() => Promise.resolve())
    vi.stubGlobal("navigator", { clipboard: { writeText } })
    const [listener] = collector([]).listeners
    renderPage("/sources#exporters", healthy, [], undefined, { listeners: [{ ...listener, address: "192.0.2.5:2055" }] })
    // The row the link points at takes the focus a frame after it opens.
    await waitFor(() => expect(Element.prototype.scrollIntoView).toHaveBeenCalled())
    await userEvent.click(screen.getByRole("button", { name: "Set up a router" }))
    expect(screen.getByText("192.0.2.5:2055")).toBeTruthy()
    await userEvent.click(screen.getByRole("button", { name: "Copy" }))
    expect(writeText).toHaveBeenCalledWith("192.0.2.5:2055")
  })
})

describe("a failing Data Source's diagnosis", () => {
  const syslog: SourceKind = {
    ...kind("syslog", "Syslog", "logs"),
    fields: [field("udp_port", "UDP port"), field("tcp_port", "TCP port")],
  }
  const error = "UDP :5514: listen udp :5514: bind: address already in use"
  const clashing: DataSource = {
    ...source("s2", "syslog", "Old access point", "failing"),
    settings: { udp_port: "5514", tcp_port: "5515" },
    health: {
      state: "failing",
      since: ago(600),
      lastError: ago(30),
      error,
      diagnosis: {
        code: "port_in_use",
        params: { port: "5514", proto: "udp", owner_source_id: "s1", owner_source_name: "Network devices", owner_source_kind: "syslog", owner_source_kind_title: "Syslog" },
        raw: error,
      },
    },
  }
  const sources = [{ ...source("s1", "syslog", "Network devices", "ok"), settings: { udp_port: "5514" } }, clashing]

  it("says it once, in Flowmon's words, and Change the port goes to the port", async () => {
    renderPage("/sources?syslog=s2", sources, [exporter("approved")], undefined, {}, { kinds: [syslog] })
    const diagnosis = screen.getByRole("group", { name: "UDP port 5514 is already used by your Syslog source Network devices" })
    // The raw error is behind Technical details, and only there.
    expect(screen.getAllByText(error)).toHaveLength(1)
    expect(within(diagnosis).getByText(error).closest("details")).toBeTruthy()
    await userEvent.click(within(diagnosis).getByRole("button", { name: "Change the port" }))
    expect(document.activeElement?.id).toBe("source-s2-udp_port")
  })

  it("gives a viewer the diagnosis without the buttons that change it", () => {
    renderPage("/sources?syslog=s2", sources, [exporter("approved")], undefined, {}, { kinds: [syslog], permissions: [] })
    const diagnosis = screen.getByRole("group", { name: /is already used by your Syslog source Network devices/ })
    expect(within(diagnosis).queryByRole("button", { name: "Change the port" })).toBeNull()
    expect(within(diagnosis).queryByRole("button", { name: "Turn off" })).toBeNull()
    expect(within(diagnosis).getByRole("link", { name: "Open Network devices" })).toBeTruthy()
  })
})

describe("a form whose switches turn fields on", () => {
  const syslog: SourceKind = {
    ...kind("syslog", "Syslog", "logs"),
    fields: [
      { key: "udp", label: "Listen on UDP", type: "bool", default: "true" },
      { ...field("udp_port", "UDP port"), enabledBy: "udp", help: "514 needs privileges.", docs: "logs.md#ports-and-docker" },
      { key: "tls", label: "Listen on TLS", type: "bool", default: "false" },
      { ...field("tls_port", "TLS port"), enabledBy: "tls" },
      { ...field("tls_cert", "TLS certificate file"), enabledBy: "tls" },
    ],
  }
  const routers: DataSource = { ...source("s1", "syslog", "Routers", "ok"), settings: { udp: "true", udp_port: "5514", tls: "false", tls_port: "6514" } }

  it("puts each switch beside the fields it turns on, and disables them while it is off", async () => {
    renderPage("/sources?syslog=s1", [routers], [exporter("approved")], undefined, {}, { kinds: [syslog] })
    const udp = screen.getByRole("group", { name: "Listen on UDP" })
    expect(within(udp).getByRole("switch", { name: /Listen on UDP/ })).toBeTruthy()
    expect((within(udp).getByLabelText("UDP port") as HTMLInputElement).disabled).toBe(false)
    expect(within(udp).getByRole("link", { name: "Read more" }).getAttribute("href")).toBe(
      "https://github.com/jkop-xyz/flowmon/blob/main/docs/logs.md#ports-and-docker",
    )

    const tls = screen.getByRole("group", { name: "Listen on TLS" })
    const port = within(tls).getByLabelText("TLS port") as HTMLInputElement
    expect(port.disabled).toBe(true)
    expect((within(tls).getByLabelText("TLS certificate file") as HTMLInputElement).disabled).toBe(true)
    await userEvent.click(within(tls).getByRole("switch", { name: /Listen on TLS/ }))
    expect(port.disabled).toBe(false)
  })
})
