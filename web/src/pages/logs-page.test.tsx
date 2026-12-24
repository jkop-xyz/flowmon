// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { TooltipProvider } from "@/components/ui/tooltip"
import type { Permission } from "@/lib/auth"
import { lineCount } from "@/lib/logs"
import { LogsPage } from "@/pages/logs-page"
import { expectLinksCarryOnlyShared, sharedQuery } from "@/test/in-app-links"
import { expectNoInternalIds } from "@/test/no-internal-ids"
import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"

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

/** Three minutes of lines up to 10:03, an error in the second. */
const histogram = {
  from: "2026-12-08T10:00:00Z",
  to: "2026-12-08T10:03:00Z",
  step: 60,
  series: [
    { severity: "error", counts: [0, 2, 0] },
    { severity: "info", counts: [5, 7, 4] },
  ],
  cutShort: [],
}

const kinds = ["otlp", "journal", "syslog"].map((name) => ({ name, title: name, category: "logs", description: "", fields: [] }))

const fetchMock = vi.fn()
const sent = () => fetchMock.mock.calls.filter(([, init]) => init?.method === "DELETE").map(([url]) => new URL(String(url), "http://x"))
const requests = (prefix: string) => fetchMock.mock.calls.map(([url]) => String(url)).filter((u) => u.startsWith(prefix))
const logRequests = () => requests("/api/logs?")

function renderLogs({ permissions, lines, sources, sourceFacets = [], facets = {}, deleted = { done: true, lines: 9059 }, at = "/logs" }: { permissions: Permission[]; lines: unknown[]; sources: unknown[]; sourceFacets?: { value: string; count: number }[]; facets?: object; deleted?: object; at?: string }) {
  fetchMock.mockImplementation((url: string, init?: RequestInit) => {
    const body = url.startsWith("/api/host-names") ? { names: {} } : url === "/api/log-store/sizes" ? { complete: true, sources: [] } : init?.method === "DELETE" ? deleted : url.startsWith("/api/logs/deletes/") ? { done: true, lines: 9059 } : url.startsWith("/api/logs/count") ? { count: 9059, cutShort: [] } : url.startsWith("/api/logs/facets")
      ? { sources: sourceFacets, hosts: [], apps: [], units: [], containers: [], cutShort: [], ...facets }
      : url.startsWith("/api/logs/histogram")
        ? histogram
        : { lines, next: "", scanned: 0, cutShort: [] }
    return Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }))
  })
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["session"], { username: "test", permissions })
  client.setQueryData(["sources"], { kinds, sources })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>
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
  localStorage.clear()
  // Radix's Select, which the filter menus are, needs these in jsdom.
  Element.prototype.scrollIntoView = () => {}
  Element.prototype.hasPointerCapture = () => false
  Element.prototype.releasePointerCapture = () => {}
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  stubViewport(DESKTOP)
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("the links on Logs", () => {
  it("keep the time range and Exporter with no log sender yet, and add nothing else of the page's", async () => {
    renderLogs({ permissions: admin, lines: [], sources: [], at: `/logs?${sharedQuery}&port=4433&page=3&flow=stray` })
    await screen.findByRole("link", { name: "Show Flowmon's own lines" })
    const hrefs = expectLinksCarryOnlyShared()
    expect(hrefs).toContain(`/sources?${sharedQuery}#kind-otlp`)
    expect(hrefs).toContain(`/logs?${sharedQuery}&own=1`)
  })

  it("open a line's Device on the time range of the lines", async () => {
    stubViewport(1600) // the Device comes after the host and the Data Source
    const device = { mac: "02:00:5e:00:00:20", label: "Mail server" }
    renderLogs({ permissions: admin, lines: [{ ...line, device }], sources: [syslog], at: "/logs?range=7d" })
    const link = await screen.findByRole("link", { name: "Mail server" })
    expect(link.getAttribute("href")).toBe("/devices/02:00:5e:00:00:20?range=7d")
  })
})

describe("Logs and Flowmon's own lines", () => {
  const excluded = () => logRequests().map((u) => new URL(u, "http://x").searchParams.getAll("excludeSource").join())
  const own = () => screen.getByRole("switch", { name: "Flowmon's own lines" })
  const open = async (at?: string) => {
    cleanup()
    fetchMock.mockClear()
    renderLogs({ permissions: admin, lines: [line], sources: [syslog], at })
    await screen.findByText("session opened")
    expect(logRequests().length).toBeGreaterThan(0)
  }

  it("shows them until they are switched off, and remembers that", async () => {
    await open()
    expect(excluded().some(Boolean)).toBe(false)

    fetchMock.mockClear()
    await userEvent.click(own())
    await screen.findByText("session opened")
    expect(excluded()).toContain("flowmon")
    expect(own().getAttribute("aria-checked")).toBe("false")

    await open()
    expect(excluded().every((s) => s === "flowmon")).toBe(true)
    // A link that asks for them, such as from Diagnostics, still shows them.
    await open("/logs?own=1")
    expect(excluded().some(Boolean)).toBe(false)

    await open()
    await userEvent.click(own())
    await open()
    expect(excluded().some(Boolean)).toBe(false)
  })

  it("says that no sender is set up while only Flowmon's own lines show", async () => {
    renderLogs({ permissions: admin, lines: [line], sources: [] })
    await screen.findByText("session opened")
    expect(screen.getByText(/new lines come only from Flowmon itself/)).toBeTruthy()
    expect(screen.getByRole("link", { name: "Add a log sender" }).getAttribute("href")).toBe("/sources#kind-otlp")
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
    // In its column, and in the line's details.
    expect(screen.getByRole("link", { name: "Network devices" }).title).toBe("Network devices (syslog)")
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

describe("the lines per step by severity", () => {
  const at = "/logs?from=2026-12-08T10:00:00Z&to=2026-12-08T10:03:00Z&host=edge"

  it("asks with the page's filters, and a severity in its legend sets the minimum severity", async () => {
    renderLogs({ permissions: ["read", "logs:read"], lines: [line], sources: [syslog], at })
    const error = await screen.findByRole("button", { name: "Show error and more severe lines" })
    const asked = new URL(requests("/api/logs/histogram")[0], "http://x").searchParams
    expect(asked.get("host")).toBe("edge")
    expect(asked.get("from")).toBe("2026-12-08T10:00:00.000Z")
    expect(screen.getByRole("button", { name: "Show info and more severe lines" }).getAttribute("aria-pressed")).toBe("false")

    fetchMock.mockClear()
    await userEvent.click(error)
    const pressed = await screen.findByRole("button", { name: "Show every severity, not only error and more severe" })
    expect(pressed.getAttribute("aria-pressed")).toBe("true")
    expect(logRequests().some((u) => new URL(u, "http://x").searchParams.get("severity") === "error")).toBe(true)
    expect(requests("/api/logs/histogram").some((u) => new URL(u, "http://x").searchParams.get("severity") === "error")).toBe(true)

    // Clicking it again shows every severity.
    await userEvent.click(pressed)
    expect((await screen.findByRole("button", { name: "Show error and more severe lines" })).getAttribute("aria-pressed")).toBe("false")
  })

  it("picks a window with the arrow keys and offers to zoom to it or open its Flows, not Logs again", async () => {
    renderLogs({ permissions: ["read", "logs:read"], lines: [line], sources: [syslog], at })
    await screen.findByRole("button", { name: "Show error and more severe lines" })
    const chart = screen.getByRole("group", { name: /^Chart\. Use the left and right arrow keys/ })
    chart.focus()
    await userEvent.keyboard("{ArrowRight}")
    const popover = await screen.findByRole("group", { name: /^Selected window/ })
    expect(popover.textContent).toContain("Zoom everything to this window")
    expect(popover.textContent).toContain("Peak info 4 lines")
    expect(screen.getByRole("link", { name: "Flows" }).getAttribute("href")).toContain("/flows?")
    expect(screen.queryByRole("link", { name: "Logs" })).toBeNull()
  })
})

describe("the filter menus", () => {
  it("list a Data Source that sent nothing in the time range, and what the lines on screen have", async () => {
    const quiet = { ...syslog, id: "14c60fe3c89b4b76", name: "Old switch" }
    renderLogs({ permissions: ["read", "logs:read"], lines: [line], sources: [syslog, quiet] })
    await screen.findByText("session opened")
    await userEvent.click(screen.getByRole("combobox", { name: "Data Source" }))
    expect(screen.getByRole("option", { name: /^Old switch/ })).toBeTruthy()
    await userEvent.keyboard("{Escape}")
    await userEvent.click(screen.getByRole("combobox", { name: "Host" }))
    expect(screen.getByRole("option", { name: line.host })).toBeTruthy()
  })

  it("list apps and units in one menu, like the column, and set one of them at a time", async () => {
    const facets = { apps: [{ value: "sshd", count: 5 }], units: [{ value: "web.service", count: 3 }] }
    renderLogs({ permissions: ["read", "logs:read"], lines: [line], sources: [syslog], facets, at: "/logs?app=sshd" })
    await screen.findByText("session opened")
    const menu = screen.getByRole("combobox", { name: "App or unit" })
    expect(menu.textContent).toContain("sshd")
    await userEvent.click(menu)
    expect(within(screen.getByRole("group", { name: "Apps" })).getAllByRole("option").map((o) => o.textContent)).toEqual(["sshd · 5"])
    expect(within(screen.getByRole("group", { name: "Units" })).getAllByRole("option").map((o) => o.textContent)).toEqual(["web.service · 3"])
    // The units aren't only those of the picked app.
    expect(requests("/api/logs/facets").some((u) => !u.includes("app="))).toBe(true)
    await userEvent.click(screen.getByRole("option", { name: /^web.service/ }))
    await vi.waitFor(() => expect(logRequests().at(-1)).toContain("unit=web.service"))
    expect(logRequests().at(-1)).not.toContain("app=")
  })

  it("show the unit of a link that sets both, and the app beside it", async () => {
    renderLogs({ permissions: ["read", "logs:read"], lines: [line], sources: [syslog], at: "/logs?app=sshd&unit=web.service" })
    await screen.findByText("session opened")
    expect(screen.getByRole("combobox", { name: "App or unit" }).textContent).toContain("web.service")
    await userEvent.click(screen.getByRole("button", { name: "Remove filter app=sshd" }))
    await vi.waitFor(() => expect(logRequests().at(-1)).not.toContain("app="))
    expect(logRequests().at(-1)).toContain("unit=web.service")
  })

  it("aren't there when they have nothing to pick", async () => {
    renderLogs({ permissions: ["read", "logs:read"], lines: [line], sources: [syslog] })
    await screen.findByText("session opened")
    expect(screen.queryByRole("combobox", { name: "Container" })).toBeNull()
    expect(screen.getByRole("combobox", { name: "App or unit" })).toBeTruthy()
  })
})

describe("an expanded line's context", () => {
  it("links to its host's minutes around it, and to the Flows and pages of what it names", async () => {
    const named = {
      ...line,
      ips: [
        { field: "sender", address: "192.0.2.5", local: true },
        { field: "remote", address: "198.51.100.7", local: false },
        { field: "peer", address: "198.51.100.7", local: false },
      ],
      device: { mac: "02:00:5e:00:00:20", label: "Edge router" },
    }
    renderLogs({ permissions: ["read", "logs:read"], lines: [named], sources: [syslog], at: "/logs?q=session&severity=info" })
    await screen.findByText("session opened")
    await userEvent.click(screen.getByRole("button", { name: "Expand line" }))
    const nav = screen.getByRole("navigation", { name: "Around this line" })
    const href = (name: string | RegExp) => new URL(within(nav).getByRole("link", { name }).getAttribute("href")!, "http://x")

    const host = href("± 2 min from this host")
    expect(host.pathname).toBe("/logs")
    expect(Object.fromEntries(host.searchParams)).toEqual({ from: "2026-12-08T09:58:00Z", to: "2026-12-08T10:02:00Z", host: "edge" })

    const flows = href("Flows of 198.51.100.7 around this time")
    expect(flows.pathname).toBe("/flows")
    expect(flows.searchParams.get("remote")).toBe("198.51.100.7")
    expect(href("Flows of 192.0.2.5 around this time").searchParams.get("host")).toBe("192.0.2.5")
    expect(href("Remote IP page of 198.51.100.7").pathname).toBe("/remote/198.51.100.7")
    expect(href("Local Host page of 192.0.2.5").pathname).toBe("/hosts/192.0.2.5")
    expect(href("Device page of Edge router").pathname).toBe("/devices/02:00:5e:00:00:20")
    // An address named twice is offered once.
    expect(within(nav).getAllByRole("link", { name: /198\.51\.100\.7/ })).toHaveLength(2)
  })
})

describe("Logs on a phone", () => {
  const long = { ...line, message: "Failed password for invalid user admin from 203.0.113.9 port 51544 ssh2 after three tries" }

  it("shows each line as a list row: time, severity, host and app on line one, then the whole message", async () => {
    stubViewport(PHONE)
    const { container } = renderLogs({ permissions: admin, lines: [long], sources: [syslog] })
    await screen.findByText(long.message)
    expect(container.querySelector("table")).toBeNull()
    const row = within(screen.getByRole("list", { name: "Log lines" })).getByRole("listitem")
    const lineOne = within(row).getByRole("button")
    expect(lineOne.textContent).toContain("info")
    expect(lineOne.textContent).toContain("edge · sshd")
    expect(lineOne.getAttribute("aria-expanded")).toBe("false")
  })

  it("keeps where a line came from whole: it wraps under the time rather than being cut", async () => {
    stubViewport(PHONE)
    const origin = { ...long, host: "app-01", app: "mail-delivery-agent-with-a-long-name" }
    renderLogs({ permissions: admin, lines: [origin], sources: [syslog] })
    await screen.findByText(origin.message)
    const sender = screen.getByText("app-01 · mail-delivery-agent-with-a-long-name")
    expect(sender.className.split(" ")).not.toContain("truncate")
    expect(sender.parentElement!.className).toContain("flex-wrap")
    // The row's title truncates; the facts line under it says where wrapping is allowed.
    expect(sender.parentElement!.className).toContain("whitespace-normal")
  })

  it("opens a line in place with its fields and the context around it", async () => {
    stubViewport(PHONE)
    renderLogs({ permissions: admin, lines: [long], sources: [syslog] })
    await screen.findByText(long.message)
    const list = screen.getByRole("list", { name: "Log lines" })
    await userEvent.click(within(list).getByRole("button", { name: /info/ }))
    expect(within(list).getByRole("button", { name: /info/ }).getAttribute("aria-expanded")).toBe("true")
    expect(screen.getByRole("navigation", { name: "Around this line" })).toBeTruthy()
    expect(screen.getByRole("button", { name: "Filter on host edge" })).toBeTruthy()
  })

  it("puts the menus behind a Filters button that says how many are set", async () => {
    stubViewport(PHONE)
    renderLogs({ permissions: admin, lines: [long], sources: [syslog], at: "/logs?severity=warning&host=edge" })
    await screen.findByText(long.message)
    expect(screen.queryByRole("combobox", { name: "Minimum severity" })).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: /Filters · 2 set/ }))
    const sheet = await screen.findByRole("dialog", { name: "Filters" })
    expect(within(sheet).getByRole("combobox", { name: "Minimum severity" })).toBeTruthy()
    expect(within(sheet).getByRole("combobox", { name: "Host" })).toBeTruthy()
  })
})

describe("the list of lines", () => {
  it("is fetched again by Search with nothing changed, up to now", async () => {
    vi.useFakeTimers({ toFake: ["Date"], now: new Date("2026-12-08T10:00:00Z") })
    renderLogs({ permissions: admin, lines: [line], sources: [syslog] })
    await screen.findByText("session opened")
    fetchMock.mockClear()
    vi.setSystemTime(new Date("2026-12-08T10:05:00Z"))
    await userEvent.click(screen.getByRole("button", { name: "Search" }))
    await vi.waitFor(() => expect(logRequests()).toHaveLength(1))
    expect(new URL(logRequests()[0], "http://x").searchParams.get("to")).toBe("2026-12-08T10:05:00.000Z")
    expect(requests("/api/logs/histogram")).toHaveLength(1)
    vi.useRealTimers()
  })

  it("shows the Data Source, and no App column when no line has an app", async () => {
    renderLogs({ permissions: admin, lines: [{ ...line, app: "" }, { ...line, app: "", source: "flowmon", message: "own" }], sources: [syslog] })
    await screen.findByText("session opened")
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Details", "Time", "Severity", "Host", "Data Source", "Message"])
    expect(screen.getByRole("link", { name: "Flowmon (internal)" })).toBeTruthy()
  })

  it("offers Flowmon itself as a Data Source while its lines are switched off", async () => {
    renderLogs({ permissions: admin, lines: [line], sources: [syslog], at: "/logs?own=0" })
    await screen.findByText("session opened")
    await userEvent.click(await screen.findByRole("combobox", { name: "Data Source" }))
    await userEvent.click(await screen.findByRole("option", { name: "Flowmon (internal)" }))
    await vi.waitFor(() => expect(logRequests().at(-1)).toContain("source=flowmon"))
    expect(logRequests().at(-1)).not.toContain("excludeSource")
  })

  it("keeps the chart above it in Live tail", async () => {
    vi.stubGlobal("EventSource", class { addEventListener() {} close() {} })
    renderLogs({ permissions: admin, lines: [line], sources: [syslog] })
    const legend = await screen.findByRole("group", { name: "Minimum severity" })
    await userEvent.click(screen.getByRole("switch", { name: "Live tail" }))
    expect(await screen.findByText("Waiting for lines that match.")).toBeTruthy()
    expect(legend.isConnected).toBe(true)
  })
})

describe("the search box", () => {
  const login = { ...line, message: "Authentication successful", fields: { accountName: "alice" } }
  const lastSearch = () => new URL(logRequests().at(-1)!, "http://x").searchParams

  it("searches messages and fields unless told otherwise, and says which field has the text", async () => {
    renderLogs({ permissions: admin, lines: [login], sources: [syslog] })
    await screen.findByText("Authentication successful")
    await userEvent.type(screen.getByRole("textbox", { name: "Search messages and fields" }), "alice{Enter}")
    await vi.waitFor(() => expect(lastSearch().get("anywhere")).toBe("alice"))
    expect(lastSearch().has("q")).toBe(false)
    expect(await screen.findByText("accountName: alice")).toBeTruthy()
    expect(new URL(requests("/api/logs/histogram").at(-1)!, "http://x").searchParams.get("anywhere")).toBe("alice")
    expect(new URL(requests("/api/logs/facets").at(-1)!, "http://x").searchParams.get("anywhere")).toBe("alice")
  })

  it("searches only messages when that is picked, replacing the other search", async () => {
    renderLogs({ permissions: admin, lines: [login], sources: [syslog], at: "/logs?anywhere=alice" })
    await screen.findByText("accountName: alice")
    await userEvent.click(screen.getByRole("combobox", { name: "Search mode" }))
    await userEvent.click(await screen.findByRole("option", { name: "Message" }))
    await userEvent.click(screen.getByRole("button", { name: "Search" }))
    await vi.waitFor(() => expect(lastSearch().get("q")).toBe("alice"))
    expect(lastSearch().has("anywhere")).toBe(false)
  })

  it("opens a link that searches messages as it was meant", async () => {
    renderLogs({ permissions: admin, lines: [login], sources: [syslog], at: "/logs?q=successful" })
    const box = await screen.findByRole("textbox", { name: "Search message text" })
    expect((box as HTMLInputElement).value).toBe("successful")
    expect(lastSearch().get("q")).toBe("successful")
  })
})

describe("Delete lines", () => {
  const open = async (at: string, permissions = admin, sources: unknown[] = [syslog], deleted?: object) => {
    renderLogs({ permissions, lines: [line], sources, at, deleted })
    await screen.findByText("session opened")
  }
  const button = () => screen.queryByRole("button", { name: "Delete lines" })
  const confirm = async () => {
    expect(await screen.findByText(lineCount(9059), { normalizer: (s) => s })).toBeTruthy()
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete lines" }))
    await vi.waitFor(() => expect(sent()).toHaveLength(1))
    return Object.fromEntries(sent()[0].searchParams)
  }

  it("is offered to those who may change Data Sources", async () => {
    await open("/logs", ["read", "logs:read"])
    expect(button()).toBeNull()
  })

  it("asks which Data Source, and never offers Flowmon's own lines", async () => {
    const other = { ...syslog, id: "1111222233334444", name: "Servers" }
    await open("/logs?source=flowmon", admin, [syslog, other])
    await userEvent.click(button()!)
    expect(screen.getByText(/Pick a Data Source to see/)).toBeTruthy()
    expect(within(screen.getByRole("dialog")).getByRole<HTMLButtonElement>("button", { name: "Delete lines" }).disabled).toBe(true)
    await userEvent.click(screen.getByRole("combobox", { name: "Data Source" }))
    expect((await screen.findAllByRole("option")).map((o) => o.textContent)).toEqual(["Every Data Source", "Network devices (syslog)", "Servers (syslog)"])
    await userEvent.click(screen.getByRole("option", { name: "Servers (syslog)" }))
    expect(await confirm()).toMatchObject({ source: other.id })
  })

  it("takes the lines the page's filters match, narrowed to the less severe", async () => {
    await open(`/logs?source=${syslog.id}&app=dns&own=0`)
    await userEvent.click(button()!)
    expect(screen.getByRole<HTMLInputElement>("radio", { name: "Lines that match this page's filters" }).getAttribute("aria-checked")).toBe("true")
    await userEvent.click(screen.getByRole("combobox", { name: "Severity" }))
    await userEvent.click(await screen.findByRole("option", { name: "Only debug" }))
    const q = await confirm()
    expect(q).toMatchObject({ source: syslog.id, app: "dns", atMost: "debug" })
    expect(q.from && q.to).toBeTruthy()
    await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  })

  it("takes old lines of every Data Source, but never Flowmon's own", async () => {
    const other = { ...syslog, id: "1111222233334444", name: "Servers" }
    await open("/logs", admin, [syslog, other])
    await userEvent.click(button()!)
    await userEvent.click(screen.getByRole("combobox", { name: "Data Source" }))
    await userEvent.click(await screen.findByRole("option", { name: "Every Data Source" }))
    await userEvent.click(screen.getByRole("radio", { name: "Old lines" }))
    const days = screen.getByRole("spinbutton", { name: "Older than (days)" })
    await userEvent.clear(days)
    expect(within(screen.getByRole("dialog")).getByRole<HTMLButtonElement>("button", { name: "Delete lines" }).disabled).toBe(true)
    await userEvent.type(days, "30")
    const q = await confirm()
    expect(sent()[0].searchParams.getAll("source")).toEqual([syslog.id, other.id])
    expect(Math.round((Date.now() - new Date(q.to).getTime()) / 86_400_000)).toBe(30)
    expect(q.from).toBeUndefined()
  })

  it("takes all lines of a Data Source up to now", async () => {
    await open(`/logs?source=${syslog.id}`)
    await userEvent.click(button()!)
    expect(await confirm()).toEqual({ source: syslog.id, to: expect.any(String) })
  })

  it("lets go of what Live tail shows, and starts it again", async () => {
    const streams: { closed: boolean; send: (lines: unknown[]) => void }[] = []
    vi.stubGlobal("EventSource", class {
      closed = false
      on: Record<string, (e: unknown) => void> = {}
      constructor() { streams.push(this) }
      addEventListener(type: string, listener: (e: unknown) => void) { this.on[type] = listener }
      close() { this.closed = true }
      send(lines: unknown[]) { this.on.lines({ data: JSON.stringify(lines), lastEventId: "1" }) }
    })
    await open(`/logs?source=${syslog.id}`)
    await userEvent.click(screen.getByRole("switch", { name: "Live tail" }))
    act(() => streams.at(-1)!.send([{ ...line, message: "to be deleted" }]))
    expect(await screen.findByText("to be deleted")).toBeTruthy()
    const before = streams.length
    await userEvent.click(button()!)
    await confirm()
    await vi.waitFor(() => expect(screen.queryByText("to be deleted")).toBeNull())
    expect(streams.length).toBe(before + 1)
    expect(streams.map((s) => s.closed)).toEqual([...Array(before).fill(true), false])
  })

  it("reads the lines again when a delete ends that went on after its answer", async () => {
    await open(`/logs?source=${syslog.id}`, admin, [syslog], { done: false, lines: 0, id: "abc" })
    await userEvent.click(button()!)
    await confirm()
    await vi.waitFor(() => expect(requests("/api/logs/deletes/abc")).toHaveLength(1), 3000)
    const asked = fetchMock.mock.calls.findIndex(([url]) => url === "/api/logs/deletes/abc")
    await vi.waitFor(() => expect(fetchMock.mock.calls.slice(asked).some(([url]) => String(url).startsWith("/api/logs?"))).toBe(true))
  })

  it("takes every line of one that is gone, and lets go of it", async () => {
    await open("/logs?source=5e1a3d1cc7027547")
    await userEvent.click(button()!)
    expect(screen.getByText(/This Data Source was deleted/)).toBeTruthy()
    expect(await confirm()).toEqual({ source: "5e1a3d1cc7027547" })
    await vi.waitFor(() => expect(logRequests().at(-1)).not.toContain("source="))
  })
})
