// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { Permission } from "@/lib/auth"
import { DNSDomainPage } from "@/pages/dns-pages"
import { DevicePage } from "@/pages/device-page"
import { LocalHostPage } from "@/pages/host-pages"
import { RemoteIPPage } from "@/pages/remote-pages"
import { SNMPDevicePage } from "@/pages/snmp-pages"
import { expectLinksCarryOnlyShared, sharedQuery, strayQuery } from "@/test/in-app-links"
import { expectPhoneRowsLinkLikeDesktop } from "@/test/row-links"
import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"

const operator: Permission[] = ["read", "labels:write", "logs:read"]
const viewer: Permission[] = ["read", "logs:read"]

const iso = "2026-01-01T00:00:00Z"
const coverage = { from: iso, to: iso, source: "raw", approximate: false }
const summary = {
  from: iso,
  to: iso,
  source: { kind: "host" },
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
const dnsSummary = {
  from: iso,
  to: iso,
  stepSeconds: 60,
  queries: 120,
  blocked: 44,
  clients: 2,
  points: [],
  topNames: [
    { name: "a.example.com", queries: 100, blocked: 0, clients: 1, last: iso },
    { name: "b.example.com", queries: 20, blocked: 44, clients: 1, last: iso },
  ],
  topBlocked: [],
  topClients: [],
  upstreams: [],
  answers: [],
}
const health = { state: "ok", since: iso, lastSuccess: iso }
const snmpDevice = {
  source: { id: "sw1", name: "core-switch", enabled: true, health },
  address: "198.51.100.9",
  interfaces: [
    { ifIndex: 1, name: "ether1", up: true },
    { ifIndex: 2, name: "ether2", up: false },
  ],
  wifi: [],
}

/** What the server answers, by path. Anything else is a 404, which a page shows as its own empty or error state. */
const routes: [RegExp, unknown][] = [
  [/^\/api\/devices\/[^/]+\/first-seen$/, { items: [] }],
  [/^\/api\/devices\/[^/]+$/, { mac: "aa:bb:cc:dd:ee:ff", vendor: "Acme", addresses: [{ address: "192.0.2.7", firstSeen: iso, lastSeen: iso }] }],
  [/^\/api\/local-hosts\/summary$/, { result: summary, incompleteFrom: iso }],
  [/^\/api\/local-hosts\/traffic$/, { result: { from: iso, to: iso, stepSeconds: 60, points: [] }, incompleteFrom: iso }],
  [/^\/api\/dns$/, { result: dnsSummary, dnsSources: 1 }],
  [/^\/api\/logs\/count$/, { count: 3, cutShort: [] }],
  [/^\/api\/remote-ips\/[^/]+$/, {
    result: {
      ...coverage, remoteIp: "203.0.113.5", receivedBytes: 5, sentBytes: 6, flows: 2, estimatedBytes: 0,
      localHosts: [{ host: "192.0.2.7", receivedBytes: 5, sentBytes: 6, totalBytes: 11, flows: 2 }],
    },
    incompleteFrom: iso,
  }],
  [/^\/api\/remote-ips\/[^/]+\/names$/, { names: [], days: 7 }],
  [/^\/api\/flows$/, { items: [], total: 0 }],
  [/^\/api\/snmp-devices\/[^/]+$/, snmpDevice],
  [/^\/api\/snmp-devices\/[^/]+\/health$/, { points: [], restarts: [] }],
]

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) => {
      const path = String(url).split("?")[0]
      const hit = routes.find(([re]) => re.test(path))
      return Promise.resolve(
        new Response(JSON.stringify(hit ? hit[1] : { error: "not in this test" }), {
          status: hit ? 200 : 404,
          headers: { "Content-Type": "application/json" },
        }),
      )
    }),
  )
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  stubViewport(DESKTOP)
  Element.prototype.scrollIntoView = () => {}
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function Where() {
  const { pathname, search, hash } = useLocation()
  return <output aria-label="where">{pathname + search + hash}</output>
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
              <Route path="/remote/:ip" element={<RemoteIPPage />} />
              <Route path="/dns/:domain" element={<DNSDomainPage />} />
              <Route path="/snmp/:id" element={<SNMPDevicePage />} />
            </Routes>
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return client
}

const where = () => screen.getByLabelText("where").textContent
/** A tab by what it shows, "Log lines · 3": the bar's text, whitespace squeezed. */
const tab = (text: RegExp) =>
  waitFor(() => {
    const hit = screen.getAllByRole("tab").find((t) => text.test((t.textContent ?? "").replace(/\s+/g, " ").trim()))
    if (!hit) throw new Error(`no tab matches ${text}: ${screen.queryAllByRole("tab").map((t) => t.textContent).join(" | ")}`)
    return hit
  })

type Case = { name: string; path: string; subject: string; tabs: RegExp[] }
const pages: Case[] = [
  { name: "a Device", path: "/devices/aa:bb:cc:dd:ee:ff", subject: "Acme device", tabs: [/^Activity/, /^Talked to/, /^DNS · 44 blocked/, /^Log lines · 3/, /^First seen · 0/] },
  { name: "a Local Host", path: "/hosts/192.0.2.7", subject: "192.0.2.7", tabs: [/^Activity/, /^Talked to/, /^DNS · 44 blocked/] },
  { name: "a Remote IP", path: "/remote/203.0.113.5", subject: "203.0.113.5", tabs: [/^Activity/, /^Talked to · 1/, /^Log lines · 3/, /^Flows · 0/] },
  { name: "a Domain", path: "/dns/example.com", subject: "example.com", tabs: [/^Activity/, /^Names · 2/, /^Who looked it up · 0/, /^Answers · 0/] },
  { name: "an SNMP device", path: "/snmp/sw1", subject: "core-switch", tabs: [/^Health/, /^Interfaces · 2/] },
]

describe.each(pages)("$name page", ({ path, subject, tabs }) => {
  it("names the subject in its h1 and shows its tabs with counts", async () => {
    renderAt(path)
    expect(await screen.findByRole("heading", { level: 1, name: subject })).toBeTruthy()
    for (const t of tabs) expect(await tab(t)).toBeTruthy()
  })

  it("has one h1 and no skipped heading level", async () => {
    renderAt(path)
    await screen.findByRole("heading", { level: 1, name: subject })
    // Every tab's panel, as it opens: the h1 is the page's, and no tab's headings skip a level.
    const user = userEvent.setup()
    for (const t of tabs) {
      await user.click(await tab(t))
      await waitFor(() => expect(screen.getAllByRole("tabpanel")).toHaveLength(1))
      const levels = screen.getAllByRole("heading").map((h) => Number(h.tagName.slice(1)))
      expect(levels.filter((l) => l === 1)).toHaveLength(1)
      levels.forEach((l, i) => expect(l - (levels[i - 1] ?? 0)).toBeLessThanOrEqual(1))
    }
  })

  it("shows only the selected tab's panel, and a tab chosen by hand lands in ?tab=", async () => {
    const user = userEvent.setup()
    renderAt(path)
    const last = await tab(tabs[tabs.length - 1]!)
    expect(screen.getAllByRole("tabpanel")).toHaveLength(1)
    await user.click(last)
    await waitFor(() => expect(where()).toContain(`tab=${last.id.split("trigger-")[1]}`))
    expect(screen.getAllByRole("tabpanel")).toHaveLength(1)
    expect(last.getAttribute("aria-selected")).toBe("true")
  })

  it("links to other pages with the time range and Exporter, and no other page's filters", async () => {
    const user = userEvent.setup()
    renderAt(`${path}?${sharedQuery}&${strayQuery}`)
    for (const t of tabs) {
      await user.click(await tab(t))
      expectLinksCarryOnlyShared()
    }
  })

  it("keeps focus on the tab after an arrow key moves the selection", async () => {
    const user = userEvent.setup()
    renderAt(path)
    const first = await tab(tabs[0]!)
    first.focus()
    await user.keyboard("{ArrowRight}")
    const second = await tab(tabs[1]!)
    await waitFor(() => expect(document.activeElement).toBe(second))
    await waitFor(() => expect(second.getAttribute("aria-selected")).toBe("true"))
  })
})

describe("?tab=", () => {
  it("opens the tab it names and survives the page being drawn again", async () => {
    renderAt("/remote/203.0.113.5?tab=flows")
    const flows = await tab(/^Flows/)
    expect(flows.getAttribute("aria-selected")).toBe("true")
    expect(where()).toContain("tab=flows")
  })

  it("falls back to the first tab for a name the page doesn't have", async () => {
    renderAt("/dns/example.com?tab=nope")
    expect((await tab(/^Activity/)).getAttribute("aria-selected")).toBe("true")
  })

  it("keeps the time range when switching tabs", async () => {
    const user = userEvent.setup()
    renderAt("/dns/example.com?range=7d")
    await user.click(await tab(/^Answers/))
    await waitFor(() => expect(where()).toContain("tab=answers"))
    expect(where()).toContain("range=7d")
  })
})

describe("a link to another detail page", () => {
  it("leaves this page's tab behind: a Device on Talked to opens its Local Host on its first tab", async () => {
    const user = userEvent.setup()
    renderAt("/devices/aa:bb:cc:dd:ee:ff?tab=talked-to&range=7d")
    expect((await tab(/^Talked to/)).getAttribute("aria-selected")).toBe("true")
    const [address] = await screen.findAllByRole("link", { name: "192.0.2.7" })
    await user.click(address)
    await waitFor(() => expect(where()).toBe("/hosts/192.0.2.7?range=7d"))
    expect((await tab(/^Activity/)).getAttribute("aria-selected")).toBe("true")
  })
})

describe("a #hash", () => {
  it("opens the tab of that name and becomes ?tab=", async () => {
    renderAt("/hosts/192.0.2.7#talked-to")
    expect((await tab(/^Talked to/)).getAttribute("aria-selected")).toBe("true")
    await waitFor(() => expect(where()).toBe("/hosts/192.0.2.7?tab=talked-to"))
  })

  it("opens the first tab for an anchor the page doesn't know", async () => {
    renderAt("/hosts/192.0.2.7#nonsense")
    expect((await tab(/^Activity/)).getAttribute("aria-selected")).toBe("true")
  })
})

describe("an empty section", () => {
  it("costs a count in the bar and no panel", async () => {
    renderAt("/devices/aa:bb:cc:dd:ee:ff")
    const empty = await tab(/^First seen · 0/)
    expect(empty.getAttribute("aria-selected")).toBe("false")
    // Only the open tab has a panel, so the empty one takes no space below the bar.
    expect(screen.getAllByRole("tabpanel")).toHaveLength(1)
    const closed = document.getElementById(empty.getAttribute("aria-controls")!)
    expect(closed === null || (closed.hidden && closed.childElementCount === 0)).toBe(true)
  })

  it("leaves out the Log lines tab for someone who can't read logs", async () => {
    renderAt("/remote/203.0.113.5", ["read"])
    await tab(/^Activity/)
    expect(screen.queryAllByRole("tab").find((t) => /^Log lines/.test(t.textContent ?? ""))).toBeUndefined()
  })
})

describe("a count still loading", () => {
  it.each(["/devices/aa:bb:cc:dd:ee:ff", "/remote/203.0.113.5"])("%s shows its Log lines tab with no count yet", async (path) => {
    const answer = globalThis.fetch
    vi.stubGlobal("fetch", (url: string) => (String(url).startsWith("/api/logs/count") ? new Promise<Response>(() => {}) : answer(url)))
    renderAt(path)
    const logs = await tab(/^Log lines/)
    expect(logs.textContent?.trim()).toBe("Log lines")
  })
})

describe("the MACs counted as a Device", () => {
  const merged = [{ mac: "02:00:5e:00:00:20", reason: "manual", mergedAt: iso }]
  const withMerged = () =>
    routes.unshift([/^\/api\/devices\/[^/]+$/, { mac: "aa:bb:cc:dd:ee:ff", vendor: "Acme", addresses: [], merged }])
  afterEach(() => routes.shift())

  it("shows a viewer which MAC counts as it, with no Undo and no form", async () => {
    withMerged()
    const user = userEvent.setup()
    renderAt("/devices/aa:bb:cc:dd:ee:ff", viewer)
    await user.click(await screen.findByRole("button", { name: "1 more MAC counts as it" }))
    const sheet = await screen.findByRole("dialog")
    expect(within(sheet).getByText("02:00:5e:00:00:20")).toBeTruthy()
    expect(within(sheet).getByText("Merged by hand")).toBeTruthy()
    expect(within(sheet).queryByRole("button", { name: "Undo" })).toBeNull()
    expect(within(sheet).queryByRole("button", { name: "Merge" })).toBeNull()
  })

  it("gives an operator the Undo and the form in the same place", async () => {
    withMerged()
    const user = userEvent.setup()
    renderAt("/devices/aa:bb:cc:dd:ee:ff")
    await user.click(await screen.findByRole("button", { name: "1 more MAC counts as it" }))
    const sheet = await screen.findByRole("dialog")
    expect(within(sheet).getByRole("button", { name: "Undo" })).toBeTruthy()
    expect(within(sheet).getByRole("button", { name: "Merge" })).toBeTruthy()
  })

  it("puts the Undo under the MAC's row on a phone, which opens in place", async () => {
    stubViewport(PHONE)
    withMerged()
    const user = userEvent.setup()
    renderAt("/devices/aa:bb:cc:dd:ee:ff")
    await user.click(await screen.findByRole("button", { name: "1 more MAC counts as it" }))
    const list = within(await screen.findByRole("dialog")).getByRole("list", { name: "Also counted as this Device" })
    expect(within(list).queryByRole("button", { name: "Undo the merge" })).toBeNull()
    await user.click(within(list).getByRole("button", { expanded: false }))
    expect(within(list).getByRole("button", { name: "Undo the merge" })).toBeTruthy()
  })
})

describe("the ⋯ menu", () => {
  it("holds Merge MAC addresses on a Device, for someone who can label", async () => {
    const user = userEvent.setup()
    renderAt("/devices/aa:bb:cc:dd:ee:ff")
    await user.click(await screen.findByRole("button", { name: "Device actions" }))
    expect(await screen.findByRole("menuitem", { name: "Merge MAC addresses" })).toBeTruthy()
  })

  it("gives a viewer no menu and no Name it", async () => {
    renderAt("/devices/aa:bb:cc:dd:ee:ff", viewer)
    await screen.findByRole("heading", { level: 1, name: "Acme device" })
    await tab(/^Activity/)
    expect(screen.queryByRole("button", { name: "Device actions" })).toBeNull()
    expect(screen.queryByRole("button", { name: /Name it|Rename/ })).toBeNull()
  })

  it("gives a viewer no label button on a Local Host", async () => {
    renderAt("/hosts/192.0.2.7", viewer)
    await screen.findByRole("heading", { level: 1, name: "192.0.2.7" })
    expect(screen.queryByRole("button", { name: /label/i })).toBeNull()
    expect(screen.queryByRole("button", { name: "Local Host actions" })).toBeNull()
  })

  it("lets an operator add a label to a Local Host", async () => {
    renderAt("/hosts/192.0.2.7")
    expect(await screen.findByRole("button", { name: "Add label" })).toBeTruthy()
  })
})

describe("a sheet with a typed name", () => {
  it.each([
    { name: "a Device", path: "/devices/aa:bb:cc:dd:ee:ff", button: "Name it", field: "Name", thing: "Device name" },
    { name: "a Local Host", path: "/hosts/192.0.2.7", button: "Add label", field: "Name", thing: "Host Label" },
  ])("on $name asks before Escape throws it away", async ({ path, button, field, thing }) => {
    const user = userEvent.setup()
    renderAt(path)
    await user.click(await screen.findByRole("button", { name: button }))
    await user.type(await screen.findByLabelText(field), "Kitchen")
    await user.keyboard("{Escape}")
    expect(await screen.findByText(`Discard this ${thing}?`)).toBeTruthy()
  })
})

describe("a table's rows link to the same place on a phone and on a desktop", () => {
  /** Answers `path` with `body` for one test, ahead of the routes above. */
  const answer = (path: RegExp, body: unknown) => routes.unshift([path, body])
  let added = 0
  const with_ = (path: RegExp, body: unknown) => {
    answer(path, body)
    added++
  }
  afterEach(() => {
    routes.splice(0, added)
    added = 0
  })

  it("a Device's Addresses", async () => {
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/devices/aa:bb:cc:dd:ee:ff"), "Addresses")
  })

  it("a Local Host's Addresses", async () => {
    const addresses = [
      { address: "192.0.2.7", receivedBytes: 1, sentBytes: 2, totalBytes: 3 },
      { address: "2001:db8::7", receivedBytes: 4, sentBytes: 5, totalBytes: 9 },
    ]
    with_(/^\/api\/local-hosts\/summary$/, { result: { ...summary, addresses }, incompleteFrom: iso })
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/hosts/192.0.2.0/24"), "Addresses")
  })

  it("a Remote IP's Local Hosts and the names it was looked up as", async () => {
    with_(/^\/api\/remote-ips\/[^/]+\/names$/, { names: [{ name: "cdn.example.com", lookups: 9, clients: 2, last: iso }], days: 7 })
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/remote/203.0.113.5?tab=talked-to"), "Local Hosts")
    cleanup()
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/remote/203.0.113.5"), "Looked up as")
  })

  it("a Domain's names, who looked it up and its answers", async () => {
    with_(/^\/api\/dns$/, {
      result: {
        ...dnsSummary,
        topClients: [{ client: "192.0.2.7", queries: 5, blocked: 1, clientName: "laptop" }],
        answers: [{ address: "203.0.113.5", queries: 4, last: iso }],
      },
      dnsSources: 1,
    })
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/dns/example.com?tab=names"), "Names")
    cleanup()
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/dns/example.com?tab=who-looked-it-up"), "Local Hosts")
    cleanup()
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/dns/example.com?tab=answers"), "Answers")
  })

  it("an SNMP device's Wi-Fi clients", async () => {
    const wifi = [{ mac: "02:00:5e:00:00:31", ifIndex: 3, interface: "wlan1", signal: -52, txRate: 6e7, rxRate: 5e7, connectedSeconds: 600, seen: iso }]
    with_(/^\/api\/snmp-devices\/[^/]+$/, { ...snmpDevice, wifi })
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/snmp/sw1?tab=wifi"), "Wi-Fi clients")
  })
})

describe("A Device's DNS", () => {
  afterEach(() => routes.shift())

  it("names the Device that had the same address, as lookups are counted by address", async () => {
    routes.unshift([
      /^\/api\/dns$/,
      { result: { ...dnsSummary, queries: 5 }, dnsSources: 1, sharedAddresses: [{ address: "192.0.2.7", devices: ["3c:5a:b4:00:00:02"] }] },
    ])
    renderAt("/devices/aa:bb:cc:dd:ee:ff?tab=dns")
    const note = await screen.findByText(/^Lookups are counted by address/)
    expect(note.textContent).toContain("192.0.2.7, also used by 3c:5a:b4:00:00:02.")
  })
})

describe("Open in Flow Explorer", () => {
  it("asks for the Remote IP alone, whatever the Explorer was last filtered to", async () => {
    renderAt("/remote/198.51.100.20?range=7d&host=192.0.2.44&port=443&page=2&flow=f1&tab=flows")
    const link = await screen.findByRole("link", { name: "Open in Flow Explorer" })
    expect(link.getAttribute("href")).toBe("/flows?range=7d&remote=198.51.100.20")
  })

  it("asks for the Domain alone", async () => {
    renderAt("/dns/example.com?exporter=198.51.100.1&host=192.0.2.44&port=443&page=2")
    const link = await screen.findByRole("link", { name: "Its traffic in the Flow Explorer" })
    expect(link.getAttribute("href")).toBe("/flows?exporter=198.51.100.1&domain=example.com")
  })
})

describe("the Log lines tab", () => {
  it.each(["/remote/203.0.113.5", "/devices/aa:bb:cc:dd:ee:ff"])("stays open on %s when a refresh of its count fails", async (path) => {
    const client = renderAt(`${path}?tab=log-lines`)
    expect((await tab(/^Log lines · 3/)).getAttribute("aria-selected")).toBe("true")
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ error: "the store is busy" }), { status: 500 })))
    await act(async () => {
      await client.refetchQueries({ queryKey: ["log-count"] })
      await new Promise((drawn) => setTimeout(drawn)) // the page hears of it a task later
    })
    expect(client.getQueryCache().find({ queryKey: ["log-count"], exact: false })?.state.status).toBe("error")
    expect((await tab(/^Log lines · 3/)).getAttribute("aria-selected")).toBe("true")
  })
})

describe("what the DNS bypass Rule is about", () => {
  let added = 0
  const answer = (path: RegExp, body: unknown) => {
    routes.unshift([path, body])
    added++
  }
  afterEach(() => {
    routes.splice(0, added)
    added = 0
  })
  const server = (bypass: boolean) => ({ server: "198.51.100.53", port: 53, flows: 2, bytes: 200, last: iso, kind: "other", bypass })

  it("warns of a Device's DNS to another server only when that is a bypass", async () => {
    answer(/^\/api\/dns-servers$/, { servers: [server(true)], dnsSources: 1 })
    renderAt("/devices/aa:bb:cc:dd:ee:ff?tab=dns")
    expect(await screen.findByText(/It also sent DNS to a server other than AdGuard Home/)).toBeTruthy()
    cleanup()
    // AdGuard Home's own box asks its upstream servers.
    answer(/^\/api\/dns-servers$/, { servers: [server(false)], dnsSources: 1 })
    renderAt("/devices/aa:bb:cc:dd:ee:ff?tab=dns")
    expect(await screen.findByRole("table", { name: "DNS servers" })).toBeTruthy()
    expect(screen.queryByText(/It also sent DNS/)).toBeNull()
  })

  it("lifts the mute of a Local Host on its page", async () => {
    const mute: Permission[] = ["read", "notifications:mute"]
    answer(/^\/api\/notifications\/mutes$/, [{ subject: "2001:db8::44", until: null, created: iso }])
    renderAt("/hosts/2001:db8::44", mute)
    expect(await screen.findByRole("button", { name: /^Unmute/ })).toBeTruthy()
    cleanup()
    renderAt("/hosts/2001:db8::45", mute)
    expect(await screen.findByRole("heading", { level: 1 })).toBeTruthy()
    expect(screen.queryByRole("button", { name: /mute/i })).toBeNull()
  })
})
