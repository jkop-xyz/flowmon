// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ExporterPicker } from "@/components/exporter-picker"
import { TimeRangePicker } from "@/components/time-range-picker"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { FlowGroupPage, FlowItem } from "@/lib/api"
import { FlowExplorerPage } from "@/pages/flow-explorer-page"
import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"

const flow: FlowItem = {
  id: "f1",
  exporter: "198.51.100.1",
  start: "2026-12-08T10:00:00Z",
  end: "2026-12-08T10:00:15Z",
  direction: "outbound",
  src: "192.0.2.44",
  dst: "198.51.100.20",
  srcPort: 47126,
  dstPort: 443,
  localHost: "192.0.2.44",
  localPort: 47126,
  peer: "198.51.100.20",
  peerPort: 443,
  protocol: 6,
  servicePort: 443,
  bytes: 2_831_155,
  packets: 2100,
  domain: "www.fabrikam.example",
}
const other: FlowItem = { ...flow, id: "f2", peer: "198.51.100.30", dst: "198.51.100.30", bytes: 1024, domain: undefined }
let inbound: FlowItem | undefined
let cappedFrom: string | undefined

const grouped: FlowGroupPage = {
  groups: [
    { key: "198.51.100.20", protocol: 0, servicePort: 0, flows: 3, bytes: 4096, packets: 9 },
    { key: "192.0.2.50", internal: true, protocol: 0, servicePort: 0, flows: 1, bytes: 1024, packets: 2 },
    { key: "", protocol: 0, servicePort: 0, flows: 1, bytes: 10, packets: 1 },
  ],
  total: 3,
}

const fetchMock = vi.fn()
const flowRequests = () => fetchMock.mock.calls.map(([url]) => String(url)).filter((u) => u.startsWith("/api/flows?"))

function Where() {
  return <p data-testid="where">{useLocation().search}</p>
}
/** The page's URL query, where it keeps its filters, sort and the open Flow. */
const query = () => new URLSearchParams(screen.getByTestId("where").textContent ?? "")

function renderExplorer(at = "/flows") {
  fetchMock.mockImplementation((url: string) => {
    if (url.startsWith("/api/flows/groups?"))
      return Promise.resolve(new Response(JSON.stringify({ ...grouped, cappedFrom }), { status: 200, headers: { "Content-Type": "application/json" } }))
    // A Flow's detail isn't what is checked here.
    if (url.startsWith("/api/flows/")) return Promise.resolve(new Response(JSON.stringify({ error: "not in this test" }), { status: 404 }))
    const body = url.startsWith("/api/flows?")
      ? { items: inbound ? [flow, other, inbound] : [flow, other], total: inbound ? 3 : 2 }
      : url.startsWith("/api/exporters/options")
        ? []
        : { names: {} }
    return Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }))
  })
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["session"], { username: "test", permissions: ["read"] })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>
        <TooltipProvider>
          <FlowExplorerPage />
          <Where />
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  inbound = undefined
  cappedFrom = undefined
  vi.stubGlobal("fetch", fetchMock.mockReset())
  Element.prototype.scrollIntoView = () => {}
  Element.prototype.hasPointerCapture = () => false
  Element.prototype.releasePointerCapture = () => {}
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("the Flow Explorer on a phone", () => {
  beforeEach(() => stubViewport(PHONE))

  it("keeps list rows in a window too narrow for the table's ten columns, as 720 px at 200 % zoom", async () => {
    stubViewport(720)
    const { container } = renderExplorer()
    await screen.findByRole("list", { name: "Flows" })
    expect(container.querySelector("table")).toBeNull()
  })

  it("lists Flows as rows, not a table: the peer and the bytes first, the Local Host and the service under them", async () => {
    const { container } = renderExplorer()
    const list = await screen.findByRole("list", { name: "Flows" })
    expect(container.querySelector("table")).toBeNull()
    const [first] = within(list).getAllByRole("listitem")
    const button = within(first).getByRole("button")
    expect(button.textContent).toBe("Outbound: www.fabrikam.example")
    expect(button.getAttribute("aria-haspopup")).toBe("dialog")
    const said = button.getAttribute("aria-describedby")!.split(" ").map((id) => document.getElementById(id)!.textContent)
    expect(said[0]).toContain("2.7 MiB")
    expect(said[1]).toContain("192.0.2.44")
    expect(said[1]).toContain("443/tcp")
    expect(said[2]).toBe("192.0.2.44:47126 → 198.51.100.20:443")
  })

  it("draws an inbound Flow's ends from the peer to the Local Host, by the Local Host's own address", async () => {
    // Behind NAT the Exporter may report the router's WAN address as the destination.
    inbound = { ...flow, id: "f3", direction: "inbound", src: "198.51.100.20", srcPort: 443, dst: "203.0.113.7", dstPort: 40000, localPort: 47126 }
    renderExplorer()
    const list = await screen.findByRole("list", { name: "Flows" })
    const button = within(within(list).getAllByRole("listitem")[2]).getByRole("button")
    const said = button.getAttribute("aria-describedby")!.split(" ").map((id) => document.getElementById(id)!.textContent)
    expect(said[2]).toBe("198.51.100.20:443 → 192.0.2.44:47126")
  })

  it("opens a Flow with a tap on its row", async () => {
    renderExplorer()
    const list = await screen.findByRole("list", { name: "Flows" })
    await userEvent.click(within(list).getAllByRole("button")[1])
    expect(query().get("flow")).toBe("f2")
  })

  it("sorts with a Sort control that does what a column header does", async () => {
    renderExplorer()
    await screen.findByRole("list", { name: "Flows" })
    await userEvent.click(screen.getByRole("button", { name: "Sort: Ended, descending" }))
    await userEvent.click(await screen.findByRole("menuitemradio", { name: "Bytes" }))
    expect(query().get("sort")).toBe("bytes")
    expect(query().get("order")).toBeNull()
    expect(flowRequests().at(-1)).toContain("sort=bytes&order=desc")

    // The sorted column again flips it, as its header does.
    await userEvent.click(screen.getByRole("button", { name: "Sort: Bytes, descending" }))
    await userEvent.click(await screen.findByRole("menuitemradio", { name: "Bytes" }))
    expect(query().get("order")).toBe("asc")
  })

  it("keeps the filters in a sheet behind a button that counts them, and closes it once they apply", async () => {
    renderExplorer("/flows?port=443&remote=198.51.100.20")
    await screen.findByRole("list", { name: "Flows" })
    expect(screen.queryByLabelText("Local Host")).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "Filters · 2 set" }))
    const sheet = await screen.findByRole("dialog", { name: "Filters" })
    await userEvent.type(within(sheet).getByLabelText("Local Host"), "192.0.2.44")
    await userEvent.click(within(sheet).getByRole("button", { name: "Filter" }))
    expect(query().get("host")).toBe("192.0.2.44")
    expect(screen.queryByRole("dialog", { name: "Filters" })).toBeNull()
    expect(screen.getByRole("button", { name: "Filters · 3 set" })).toBeTruthy()
  })

  it("groups from the filter sheet, and a tap on a group opens its Flows", async () => {
    renderExplorer("/flows?port=443")
    await screen.findByRole("list", { name: "Flows" })
    await userEvent.click(screen.getByRole("button", { name: "Filters · 1 set" }))
    const sheet = await screen.findByRole("dialog", { name: "Filters" })
    await userEvent.click(within(sheet).getByLabelText("Group by"))
    await userEvent.click(await screen.findByRole("option", { name: "Peer" }))
    expect(query().get("group")).toBe("peer")
    expect(screen.queryByRole("dialog", { name: "Filters" })).toBeNull()
    const list = await screen.findByRole("list", { name: "Flows by Peer" })
    const [first, , transit] = within(list).getAllByRole("listitem")
    expect(within(transit).queryByRole("button")).toBeNull()
    await userEvent.click(within(first).getByRole("button"))
    expect(query().get("remote")).toBe("198.51.100.20")
    expect(query().get("port")).toBe("443")
    expect(query().get("group")).toBeNull()
  })

  it("draws the directions as toggle chips", async () => {
    renderExplorer()
    await screen.findByRole("list", { name: "Flows" })
    const group = screen.getByRole("group", { name: "Direction" })
    await userEvent.click(within(group).getByRole("button", { name: "Inbound" }))
    expect(query().get("direction")).toBe("inbound")
    expect(within(group).getByRole("button", { name: "Inbound" }).getAttribute("aria-pressed")).toBe("true")
  })
})

describe("the Flow Explorer on a desktop", () => {
  beforeEach(() => stubViewport(DESKTOP))

  it("keeps the table with its sortable headers, and the filters on the page", async () => {
    renderExplorer()
    const table = await screen.findByRole("table")
    expect(within(table).getByRole("button", { name: "Bytes" })).toBeTruthy()
    expect(screen.queryByRole("list", { name: "Flows" })).toBeNull()
    expect(screen.getByLabelText("Local Host")).toBeTruthy()
    expect(screen.queryByRole("button", { name: /^Filters/ })).toBeNull()
  })

  it("draws each Flow with both ends' addresses and ports, with its day's date once above them", async () => {
    renderExplorer()
    const table = await screen.findByRole("table")
    const [, ...body] = within(table).getAllByRole("row")
    expect(body).toHaveLength(3)
    expect(body[0].textContent).toContain("2026")
    expect(within(body[0]).getAllByRole("cell")).toHaveLength(1)
    for (const row of body.slice(1)) {
      expect(row.textContent).not.toContain("2026")
      expect(row.textContent).toContain("192.0.2.44 port 47126")
    }
    expect(body[1].textContent).toContain("198.51.100.20 port 443")
    expect(body[2].textContent).toContain("198.51.100.30 port 443")
  })

  it("groups by Peer over the same filters, and a group opens its Flows", async () => {
    renderExplorer("/flows?port=443&group=peer")
    const table = await screen.findByRole("table")
    expect(within(table).getByRole("columnheader", { name: "Peer" })).toBeTruthy()
    const request = fetchMock.mock.calls.map(([url]) => String(url)).find((u) => u.startsWith("/api/flows/groups?"))!
    expect(request).toContain("port=443")
    expect(request).toContain("by=peer")
    expect(flowRequests()).toHaveLength(0)
    expect(within(table).getByText("No Peer (Transit Flows)")).toBeTruthy()
    expect(screen.queryByRole("button", { name: "Next page" })).toBeNull()

    // An Internal Peer is a Local Host: its Flows are those with it at either end.
    await userEvent.click(within(table).getByRole("button", { name: /192\.0\.2\.50/ }))
    expect(query().get("host")).toBe("192.0.2.50")
    expect(query().get("remote")).toBe("192.0.2.50")
    expect(query().get("group")).toBeNull()
  })

  it("says when Peers were summed over only the last 7 days of a longer range", async () => {
    renderExplorer("/flows?group=peer")
    await screen.findByRole("table")
    expect(screen.queryByText(/Peers are summed over the last 7 days/)).toBeNull()
    cleanup()
    cappedFrom = "2026-11-11T12:00:00Z"
    renderExplorer("/flows?group=peer")
    expect(await screen.findByText(/Peers are summed over the last 7 days of this time range, from .*2026/)).toBeTruthy()
  })

  it("opens a Flow from the keyboard, and gives focus back to its row when the sheet closes", async () => {
    const user = userEvent.setup()
    renderExplorer()
    const table = await screen.findByRole("table")
    const [open] = within(table).getAllByRole("button", { name: /^Flow that ended / })
    expect(open.getAttribute("aria-haspopup")).toBe("dialog")
    open.focus()
    await user.keyboard("{Enter}")
    await waitFor(() => expect(query().get("flow")).toBe("f1"))
    await screen.findByRole("dialog", { name: "Flow" })
    await user.keyboard("{Escape}")
    await waitFor(() => expect(query().get("flow")).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(open))
  })
})

describe("the Flow Explorer's page number", () => {
  /** 120 Flows whatever is asked, a page of them at a time, as the server counts them. */
  const answer = (url: string) => {
    const asked = new URL(url, "http://flowmon.example")
    const limit = Number(asked.searchParams.get("limit"))
    const offset = Number(asked.searchParams.get("offset"))
    if (asked.pathname === "/api/flows" && offset > 100_000) return new Response(JSON.stringify({ error: "offset must be at most 100000" }), { status: 400 })
    const body =
      asked.pathname === "/api/flows"
        ? { items: Array.from({ length: Math.max(0, Math.min(limit, 120 - offset)) }, (_, i) => ({ ...flow, id: `f${offset + i}` })), total: 120, rawFrom: "2026-01-01T00:00:00Z" }
        : asked.pathname === "/api/exporters/options"
          ? [{ address: "198.51.100.1", name: "edge-router" }, { address: "198.51.100.2", name: "branch" }]
          : { names: {} }
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } })
  }
  const open = (at: string) => {
    fetchMock.mockImplementation((url: string) => Promise.resolve(answer(url)))
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
    client.setQueryData(["session"], { username: "test", permissions: ["read"] })
    client.setQueryData(["exporters"], { exporters: [] })
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[at]}>
          <TooltipProvider>
            <ExporterPicker />
            <TimeRangePicker />
            <FlowExplorerPage />
            <Where />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    )
  }
  const lastOffset = () => new URL(flowRequests().at(-1)!, "http://flowmon.example").searchParams.get("offset")
  beforeEach(() => stubViewport(DESKTOP))

  it("goes back to the first when the time range changes", async () => {
    const user = userEvent.setup()
    open("/flows?range=7d&page=1&port=443")
    await screen.findByText("101–120 of 120 Flows")
    await user.click(screen.getByRole("button", { name: /^Time range/ }))
    await user.click(await screen.findByRole("button", { name: "Last 15 minutes" }))
    await screen.findByText("1–100 of 120 Flows")
    expect(query().toString()).toBe("range=15m&port=443")
    expect(lastOffset()).toBe("0")
  })

  it("goes back to the first when the Exporter changes", async () => {
    const user = userEvent.setup()
    open("/flows?page=1&port=443")
    await screen.findByText("101–120 of 120 Flows")
    await user.click(screen.getByRole("combobox", { name: /Exporter/ }))
    await user.click(await screen.findByRole("option", { name: /branch/ }))
    await screen.findByText("1–100 of 120 Flows")
    expect(query().toString()).toBe("port=443&exporter=198.51.100.2")
  })

  it.each([["just past the end", "4"], ["past what the server can skip", "5000"], ["not a number of pages", "1e999"]])(
    "shows the last page for one in the address that is %s",
    async (_, page) => {
      open(`/flows?page=${page}&port=443`)
      await screen.findByText("101–120 of 120 Flows")
      expect(screen.queryByText("No raw Flows match in this time range.")).toBeNull()
      expect(query().toString()).toBe("page=1&port=443")
    },
  )
})
