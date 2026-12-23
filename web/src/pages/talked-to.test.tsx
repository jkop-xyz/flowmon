// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { HostPeers, PeerRow, SharedAddress } from "@/lib/api"
import type { Permission } from "@/lib/auth"
import { countedNote } from "@/lib/format"
import { DevicePage } from "@/pages/device-page"
import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"
import { LocalHostPage } from "@/pages/host-pages"

const operator: Permission[] = ["read", "labels:write", "logs:read"]
const viewer: Permission[] = ["read"]
const iso = "2026-01-01T00:00:00Z"

const row = (r: Partial<PeerRow> & Pick<PeerRow, "peer" | "kind">): PeerRow => ({
  protocol: 6,
  servicePort: 443,
  receivedBytes: 0,
  sentBytes: 0,
  totalBytes: 0,
  flows: 1,
  ...r,
})
const rows: PeerRow[] = [
  row({
    peer: "198.51.100.1",
    kind: "remote",
    servicePort: 443,
    country: "AU",
    receivedBytes: 1000,
    sentBytes: 100,
    totalBytes: 1100,
  }),
  row({
    peer: "198.51.100.1",
    kind: "remote",
    servicePort: 53,
    protocol: 17,
    country: "AU",
    sentBytes: 30,
    totalBytes: 30,
  }),
  row({ peer: "198.51.100.1", kind: "remote", servicePort: 8443, country: "AU", sentBytes: 20, totalBytes: 20 }),
  row({ peer: "198.51.100.2", kind: "remote", servicePort: 443, country: "US", sentBytes: 500, totalBytes: 500 }),
  row({ peer: "192.0.2.20", kind: "local", servicePort: 445, receivedBytes: 70, totalBytes: 70 }),
]
const exact: HostPeers = { from: iso, to: iso, exact: true, items: rows }

const summary = {
  from: iso,
  to: iso,
  source: "minute",
  addresses: [],
  receivedBytes: 10,
  sentBytes: 20,
  remoteBytes: 30,
  internalBytes: 0,
  flows: 4,
  estimatedBytes: 0,
  ports: [],
  countries: [],
  asns: [],
}

let peers: HostPeers
let sharedAddresses: SharedAddress[] | undefined
let router: boolean
let urls: string[]
/** Leaves the peers request unanswered, as while it loads. */
let holdPeers = false

beforeEach(() => {
  peers = exact
  sharedAddresses = undefined
  router = false
  urls = []
  holdPeers = false
  const answers: [RegExp, () => unknown][] = [
    [/^\/api\/local-hosts\/peers$/, () => ({ result: peers, incompleteFrom: iso, sharedAddresses })],
    [/^\/api\/local-hosts\/summary$/, () => ({ result: summary, incompleteFrom: iso })],
    [
      /^\/api\/local-hosts\/traffic$/,
      () => ({ result: { from: iso, to: iso, stepSeconds: 60, points: [] }, incompleteFrom: iso }),
    ],
    [
      /^\/api\/devices\/[^/]+$/,
      () => ({ mac: "aa:bb:cc:dd:ee:ff", router, addresses: [{ address: "192.0.2.7", firstSeen: iso, lastSeen: iso }] }),
    ],
    [/^\/api\/service-names/, () => ({ names: [] })],
    [/^\/api\/device-labels$/, () => ({ labels: { "3c:5a:b4:00:00:02": "Laptop" } })],
  ]
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) => {
      urls.push(String(url))
      if (holdPeers && String(url).startsWith("/api/local-hosts/peers")) return new Promise<Response>(() => {})
      const hit = answers.find(([re]) => re.test(String(url).split("?")[0]))
      return Promise.resolve(
        new Response(JSON.stringify(hit ? hit[1]() : { error: "not in this test" }), {
          status: hit ? 200 : 404,
          headers: { "Content-Type": "application/json" },
        }),
      )
    }),
  )
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
  stubViewport(DESKTOP)
  Element.prototype.scrollIntoView = () => {}
  Element.prototype.hasPointerCapture = () => false
  Element.prototype.releasePointerCapture = () => {}
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function Where() {
  const { pathname, search } = useLocation()
  return <output aria-label="where">{pathname + search}</output>
}

function renderAt(path: string, permissions: Permission[] = operator) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["session"], { username: "ann", permissions })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <TooltipProvider>
          <ConfirmProvider>
            <Where />
            <Routes>
              <Route path="/devices/:mac" element={<DevicePage />} />
              <Route path="/hosts/*" element={<LocalHostPage />} />
            </Routes>
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const where = () => screen.getByLabelText("where").textContent
const table = async () => within(await screen.findByRole("table"))
const hrefOf = (name: RegExp | string) => screen.getByRole("link", { name }).getAttribute("href")!
const params = (href: string) => new URLSearchParams(href.split("?")[1])

describe("A router's page", () => {
  it("says its traffic passed through it and is counted for the hosts behind it", async () => {
    router = true
    renderAt("/devices/aa:bb:cc:dd:ee:ff")
    expect(await screen.findByText(/passed through it, and the Devices list counts it under the hosts behind it/)).toBeTruthy()
  })
})

describe("Talked to", () => {
  it("names the Devices that had the same address where the rows are counted by address", async () => {
    peers = { ...exact, exact: false, reason: "range", source: "hour" }
    sharedAddresses = [{ address: "192.0.2.7", devices: ["3c:5a:b4:00:00:02", "3c:5a:b4:00:00:03"] }]
    renderAt("/devices/aa:bb:cc:dd:ee:ff?tab=talked-to")
    const note = await screen.findByText(/^Remote IPs are counted by address/)
    await waitFor(() => expect(note.textContent).toContain("192.0.2.7, also used by Laptop, 3c:5a:b4:00:00:03."))
    expect(hrefOf("Laptop")).toContain("/devices/3c:5a:b4:00:00:02")
  })

  it("has no such note when no other Device had the address", async () => {
    renderAt("/devices/aa:bb:cc:dd:ee:ff?tab=talked-to")
    await table()
    expect(screen.queryByText(/counted by address/)).toBeNull()
  })

  it("is one table with a Peer on each row, its services, country and bytes, and counts its Peers in the tab", async () => {
    renderAt("/hosts/192.0.2.7?tab=talked-to")
    const t = await table()
    // Three Peers, though five (Peer, service) rows: the busiest Peer first, with its two busiest services and "+ 1 more".
    const body = t.getAllByRole("row").slice(1)
    expect(body).toHaveLength(3)
    expect(within(body[0]!).getByText("198.51.100.1", { selector: "td *" })).toBeTruthy()
    expect(body[0]!.textContent).toContain("443/tcp")
    expect(body[0]!.textContent).toContain("53/udp")
    expect(body[0]!.textContent).toContain("+ 1 more")
    expect(body[0]!.textContent).toContain("AU")
    expect(body[0]!.textContent).toContain("1.1 KiB") // 1150 bytes received and sent
    expect(body[2]!.textContent).toContain("192.0.2.20")
    expect(body[2]!.textContent).toContain("445/tcp")
    expect(screen.getByRole("tab", { name: /Talked to/ }).textContent).toMatch(/Talked to\s*·\s*3/)
    // The old tables are gone.
    expect(screen.queryByText("Local Peers")).toBeNull()
    expect(screen.queryByText("Remote IPs")).toBeNull()
  })

  it("groups by service when ?by=service, a row per service with the Peers behind it", async () => {
    renderAt("/hosts/192.0.2.7?tab=talked-to&by=service")
    const t = await table()
    const body = t.getAllByRole("row").slice(1)
    // 443/tcp has two Peers (1100 + 500), then 445, 53/udp and 8443.
    expect(body).toHaveLength(4)
    expect(body[0]!.textContent).toContain("443/tcp")
    expect(body[0]!.textContent).toContain("+ 1 more")
    expect(body[0]!.textContent).toContain("1.6 KiB")
    expect(screen.getByRole("columnheader", { name: "Service" })).toBeTruthy()
    expect(screen.getByRole("combobox", { name: "Group by" }).textContent).toContain("Service")
  })

  it("changes the grouping from the Group by choice and keeps it in ?by=", async () => {
    const user = userEvent.setup()
    renderAt("/hosts/192.0.2.7?tab=talked-to")
    await table()
    await user.click(screen.getByRole("combobox", { name: "Group by" }))
    await user.click(await screen.findByRole("option", { name: "Service" }))
    await waitFor(() => expect(where()).toContain("by=service"))
    expect(screen.getByRole("columnheader", { name: "Peers" })).toBeTruthy()
    await user.click(screen.getByRole("combobox", { name: "Group by" }))
    await user.click(await screen.findByRole("option", { name: "Peer" }))
    await waitFor(() => expect(where()).not.toContain("by="))
  })

  it("opens the Flow Explorer on exactly the host and the Peer, and the Logs on the lines from the host that mention it", async () => {
    renderAt("/hosts/192.0.2.7?tab=talked-to&range=6h")
    await table()
    // A Remote IP: the pair, all its services; the page's time range and nothing of its tab or grouping.
    const remote = params(hrefOf("Flows with 198.51.100.1"))
    expect(Object.fromEntries(remote)).toEqual({ host: "192.0.2.7", remote: "198.51.100.1", range: "6h" })
    // A Local Peer: the same, which the Flow Explorer matches in either direction of an Internal Flow.
    expect(Object.fromEntries(params(hrefOf("Flows with 192.0.2.20")))).toEqual({
      host: "192.0.2.7",
      remote: "192.0.2.20",
      range: "6h",
    })
    expect(hrefOf("Flows with 198.51.100.1").startsWith("/flows?")).toBe(true)
    const logs = hrefOf("Logs mentioning 198.51.100.1")
    expect(logs.startsWith("/logs?")).toBe(true)
    expect(Object.fromEntries(params(logs))).toEqual({ address: "192.0.2.7", mention: "198.51.100.1", range: "6h" })
  })

  it("filters by the Device on a Device's page", async () => {
    renderAt("/devices/aa:bb:cc:dd:ee:ff?tab=talked-to")
    await table()
    expect(Object.fromEntries(params(hrefOf("Flows with 198.51.100.2")))).toMatchObject({
      device: "aa:bb:cc:dd:ee:ff",
      remote: "198.51.100.2",
    })
    expect(Object.fromEntries(params(hrefOf("Logs mentioning 198.51.100.2")))).toMatchObject({
      device: "aa:bb:cc:dd:ee:ff",
      mention: "198.51.100.2",
    })
    expect(
      urls.some(
        (u) => u.startsWith("/api/local-hosts/peers?") && u.includes("host=device%3Aaa%3Abb%3Acc%3Add%3Aee%3Aff"),
      ),
    ).toBe(true)
  })

  it("opens a service's Flows by its port and protocol when grouped by service", async () => {
    renderAt("/hosts/192.0.2.7?tab=talked-to&by=service")
    await table()
    expect(Object.fromEntries(params(hrefOf("Flows with 53/17")))).toMatchObject({
      host: "192.0.2.7",
      port: "53",
      protocol: "17",
    })
    // A service has no Peer to look for in the logs.
    expect(screen.queryByRole("link", { name: /^Logs/ })).toBeNull()
  })

  it("leaves out the Logs pivot for someone who can't read logs", async () => {
    renderAt("/hosts/192.0.2.7?tab=talked-to", viewer)
    await table()
    expect(screen.getAllByRole("link", { name: /^Flows with / }).length).toBe(3)
    expect(screen.queryByRole("link", { name: /^Logs mentioning/ })).toBeNull()
  })

  it("says it is approximate for a range with no raw Flows: no services, nothing to group by", async () => {
    peers = {
      from: iso,
      to: iso,
      exact: false,
      source: "hour",
      items: [
        row({
          peer: "198.51.100.1",
          kind: "remote",
          protocol: 0,
          servicePort: 0,
          country: "AU",
          receivedBytes: 5,
          totalBytes: 5,
        }),
        row({ peer: "192.0.2.20", kind: "local", protocol: 0, servicePort: 0, sentBytes: 3, totalBytes: 3 }),
      ],
    }
    renderAt("/hosts/192.0.2.7?tab=talked-to&by=service&range=30d")
    const t = await table()
    expect(
      screen.getByText(
        "Approximate: this range is longer than a day, so these rows come from summaries without services. Choose 24 hours or less for services. " + countedNote({ source: "hour", from: iso, to: iso }),
      ),
    ).toBeTruthy()
    expect(t.getAllByRole("row").slice(1)).toHaveLength(2) // Peers, whatever ?by= says
    expect(screen.getByRole("combobox", { name: "Group by" }).hasAttribute("disabled")).toBe(true)
    // The Flows pivot still names the pair.
    expect(Object.fromEntries(params(hrefOf("Flows with 198.51.100.1")))).toMatchObject({
      host: "192.0.2.7",
      remote: "198.51.100.1",
    })
  })

  it("says Flowmon no longer keeps the raw Flows when the range starts before them", async () => {
    peers = { from: iso, to: iso, exact: false, source: "hour", reason: "retention", items: [rows[3]!] }
    renderAt("/hosts/192.0.2.7?tab=talked-to&range=24h")
    await table()
    expect(
      screen.getByText(
        "Approximate: Flowmon no longer keeps the raw Flows from that far back, so these rows come from summaries without services. " + countedNote({ source: "hour", from: iso, to: iso }),
      ),
    ).toBeTruthy()
    expect(screen.queryByText(/Choose 24 hours/)).toBeNull()
  })

  it("shows an unnamed Peer's address once, in the one Peer column", async () => {
    renderAt("/hosts/192.0.2.7?tab=talked-to")
    const t = await table()
    expect(t.queryByRole("columnheader", { name: "Name" })).toBeNull()
    expect(t.queryByRole("columnheader", { name: "Address" })).toBeNull()
    expect(t.getByRole("columnheader", { name: "Peer" })).toBeTruthy()
    const first = t.getAllByRole("row")[1]!
    expect(within(first).getAllByText("198.51.100.1")).toHaveLength(1)
  })

  it("shows no count on the tab until Peers have loaded", async () => {
    holdPeers = true
    renderAt("/hosts/192.0.2.7?tab=talked-to")
    const tab = await screen.findByRole("tab", { name: /Talked to/ })
    expect(tab.textContent?.trim()).toBe("Talked to")
  })

  it("opens a service with no port, as ICMP, by its protocol alone", async () => {
    peers = { ...exact, items: [row({ peer: "198.51.100.2", kind: "remote", protocol: 1, servicePort: 0, totalBytes: 9 })] }
    renderAt("/hosts/192.0.2.7?tab=talked-to&by=service")
    await table()
    expect(Object.fromEntries(params(hrefOf("Flows with 0/1")))).toEqual({ host: "192.0.2.7", protocol: "1" })
  })

  it("says when it left out quieter rows", async () => {
    peers = { ...exact, truncated: true }
    renderAt("/hosts/192.0.2.7?tab=talked-to")
    expect(await screen.findByText(/^Showing the busiest 5 rows/)).toBeTruthy()
    expect(screen.getByRole("tab", { name: /Talked to/ }).textContent).toMatch(/Talked to\s*·\s*3\+/)
  })

  it("follows the time range window from the URL, which is where the chart selection will write it", async () => {
    renderAt("/hosts/192.0.2.7?tab=talked-to&from=2026-01-01T10:00:00Z&to=2026-01-01T10:30:00Z")
    await table()
    const asked = urls.filter((u) => u.startsWith("/api/local-hosts/peers?"))
    expect(asked.length).toBeGreaterThan(0)
    for (const u of asked) {
      const p = new URLSearchParams(u.split("?")[1])
      expect([p.get("from"), p.get("to")]).toEqual(["2026-01-01T10:00:00.000Z", "2026-01-01T10:30:00.000Z"])
    }
  })

  it("says so when nothing talked to it", async () => {
    peers = { ...exact, items: [] }
    renderAt("/hosts/192.0.2.7?tab=talked-to")
    expect(await screen.findByText("No traffic with other hosts in this time range.")).toBeTruthy()
    expect(screen.queryByRole("table")).toBeNull()
    expect(screen.getByRole("tab", { name: /Talked to/ }).textContent).toMatch(/Talked to\s*·\s*0/)
  })
})

describe("Talked to on a phone", () => {
  it("lists each Peer as a row, and opening one gives its page, Flows and Logs", async () => {
    stubViewport(PHONE)
    renderAt("/hosts/192.0.2.7?tab=talked-to")
    const list = await screen.findByRole("list", { name: "Peers" })
    expect(screen.queryByRole("table")).toBeNull()
    const rows = within(list).getAllByRole("listitem")
    expect(rows).toHaveLength(3)
    expect(rows[0]!.textContent).toContain("AU")
    expect(rows[0]!.textContent).toContain("443/tcp")
    await userEvent.click(within(rows[0]!).getByRole("button", { expanded: false }))
    expect(within(rows[0]!).getByRole("link", { name: "Flows with 198.51.100.1" })).toBeTruthy()
    expect(within(rows[0]!).getByRole("link", { name: "Logs mentioning 198.51.100.1" })).toBeTruthy()
    expect(within(rows[0]!).getByRole("link", { name: "198.51.100.1" }).getAttribute("href")).toMatch(/^\/remote\/198\.51\.100\.1/)
  })
})
