// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { TooltipProvider } from "@/components/ui/tooltip"
import type { FlowItem } from "@/lib/api"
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

const fetchMock = vi.fn()
const flowRequests = () => fetchMock.mock.calls.map(([url]) => String(url)).filter((u) => u.startsWith("/api/flows?"))

function Where() {
  return <p data-testid="where">{useLocation().search}</p>
}
/** The page's URL query, where it keeps its filters, sort and the open Flow. */
const query = () => new URLSearchParams(screen.getByTestId("where").textContent ?? "")

function renderExplorer(at = "/flows") {
  fetchMock.mockImplementation((url: string) => {
    // A Flow's detail isn't what is checked here.
    if (url.startsWith("/api/flows/")) return Promise.resolve(new Response(JSON.stringify({ error: "not in this test" }), { status: 404 }))
    const body = url.startsWith("/api/flows?")
      ? { items: [flow, other], total: 2 }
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
    const said = button.getAttribute("aria-describedby")!.split(" ").map((id) => document.getElementById(id)!.textContent)
    expect(said[0]).toContain("2.7 MiB")
    expect(said[1]).toContain("192.0.2.44")
    expect(said[1]).toContain("443/tcp")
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
    expect(within(table).getByRole("button", { name: "Sort by Bytes" })).toBeTruthy()
    expect(screen.queryByRole("list", { name: "Flows" })).toBeNull()
    expect(screen.getByLabelText("Local Host")).toBeTruthy()
    expect(screen.queryByRole("button", { name: /^Filters/ })).toBeNull()
  })

  it("opens a Flow from the keyboard, and gives focus back to its row when the sheet closes", async () => {
    const user = userEvent.setup()
    renderExplorer()
    const table = await screen.findByRole("table")
    const [open] = within(table).getAllByRole("button", { name: /^Open the Flow that ended / })
    open.focus()
    await user.keyboard("{Enter}")
    await waitFor(() => expect(query().get("flow")).toBe("f1"))
    await screen.findByRole("dialog", { name: "Flow" })
    await user.keyboard("{Escape}")
    await waitFor(() => expect(query().get("flow")).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(open))
  })
})
