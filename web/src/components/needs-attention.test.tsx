// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { NeedsAttention } from "@/components/needs-attention"
import {
  NetworkError,
  type Channel,
  type CollectionStatus,
  type DataSource,
  type ExporterStatus,
  type NotificationEvent,
  type RouterOSOverview,
} from "@/lib/api"
import { useSetupMode } from "@/lib/attention"
import { digestOf } from "@/test/event-digest"

const exporter = (address: string, approval: ExporterStatus["approval"], over: Partial<ExporterStatus> = {}) =>
  ({
    address,
    approval,
    name: "",
    role: "edge",
    classificationMode: "address",
    pendingDroppedRecords: 0,
    templates: [],
    seen: true,
    lastSeen: new Date().toISOString(),
    ...over,
  }) as ExporterStatus

const source = (name: string, kind: string, state: DataSource["health"]["state"], error?: string) =>
  ({ id: name, name, kind, settings: {}, health: { state, diagnosis: error ? { code: "unknown", raw: error } : undefined } }) as unknown as DataSource

const channel = (id: string, over: Partial<Channel> = {}) =>
  ({ id, name: id, enabled: true, kind: "webhook", kindName: "Webhook", settings: {}, secretsSet: [], ...over }) as Channel

const event = (n: number, over: Partial<NotificationEvent> = {}): NotificationEvent => ({
  id: `e${n}`,
  time: new Date(Date.now() - n * 60_000).toISOString(),
  rule: "dns_bypass",
  ruleName: "DNS bypass",
  kind: "bypass",
  kindLabel: "DNS bypasses AdGuard Home",
  subject: "02:00:00:00:00:01",
  title: "Phone bypasses AdGuard Home",
  body: `Phone sent DNS to 198.51.100.${n} instead of AdGuard Home (1 Flow).`,
  servers: [`198.51.100.${n}`],
  deliveries: [],
  ...over,
})

type World = {
  exporters?: ExporterStatus[]
  sources?: DataSource[]
  channels?: Channel[]
  events?: NotificationEvent[]
  dismissed?: boolean
  wan?: Record<string, boolean>
  collection?: Partial<CollectionStatus>
  /** Queries to leave unanswered (they stay loading) or to make fail. */
  loading?: string[]
  /** The health check says Flowmon can't be reached. */
  unreachable?: boolean
  routeros?: RouterOSOverview
  publicUrl?: string
  /** The server's clock when it answered. */
  serverNow?: string
}

function Block() {
  return <NeedsAttention mode={useSetupMode()} />
}

function renderBlock({
  exporters = [],
  sources = [],
  channels = [],
  events = [],
  dismissed = false,
  wan = {},
  collection = {},
  loading = [],
  unreachable = false,
  routeros = { devices: [], notices: [] },
  publicUrl = "",
  serverNow = new Date().toISOString(),
}: World) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["exporters"], { now: serverNow, started: new Date(0).toISOString(), exporters, listeners: [{ address: "0.0.0.0:2055" }] })
  client.setQueryData(["sources"], { kinds: [], sources })
  client.setQueryData(["status"], { collection: { approvedExporters: 1, quiet: false, warnAfterSeconds: 300, ...collection } })
  if (!loading.includes("channels")) client.setQueryData(["notification-channels"], channels)
  if (!loading.includes("events")) client.setQueryData(["notification-events", "attention"], digestOf(events))
  if (unreachable) {
    client
      .getQueryCache()
      .build(client, { queryKey: ["health"] })
      .setState({ status: "error", error: new NetworkError(new TypeError("Failed to fetch")), errorUpdatedAt: Date.now() })
  }
  client.setQueryData(["getting-started"], { dismissed })
  client.setQueryData(["overview-routeros"], routeros)
  client.setQueryData(["settings"], { publicUrl: { value: publicUrl, locked: false, env: "" } })
  client.setQueryData(["session"], { username: "test", permissions: ["read", "exporters:write", "preferences:write"] })
  for (const [address, hasWan] of Object.entries(wan)) {
    if (loading.includes("interfaces")) break
    client.setQueryData(["interfaces", address], {
      hasInterfaceNumbers: true,
      interfaces: [{ index: 1, role: hasWan ? "wan" : "lan" }],
    })
  }
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ConfirmProvider>
          <Block />
          <Where />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

function Where() {
  const { pathname, search } = useLocation()
  return <output aria-label="where">{pathname + search}</output>
}

const fetchMock = vi.fn()
beforeEach(() => {
  fetchMock.mockReset().mockImplementation(async (_url: string, init?: RequestInit) => {
    if (init?.method === "PUT") return new Response(init.body as string, { status: 200 })
    return new Response("{}", { status: 200 })
  })
  vi.stubGlobal("fetch", fetchMock)
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const step = (title: string) => screen.getByText(title).closest("li")!

describe("Getting started", () => {
  it("asks for a router and says where to send Flows, on a fresh install", () => {
    renderBlock({})
    expect(screen.getByText("Getting started")).toBeTruthy()
    expect(step("Router sending Flows").textContent).toContain("Point the router's IPFIX or NetFlow export at this server's address, UDP port 2055 (NetFlow).")
    expect(within(step("Admin account created")).getByLabelText("Done")).toBeTruthy()
    expect(within(step("Router approved")).getByLabelText("Not yet")).toBeTruthy()
  })

  it("names the Public URL's host as where to send Flows when one is set", () => {
    renderBlock({ publicUrl: "https://flowmon.example.test/" })
    expect(step("Router sending Flows").textContent).toContain("export at flowmon.example.test, UDP port 2055 (NetFlow).")
  })

  it("names the waiting router, its dropped Flows and an Approve button", async () => {
    renderBlock({ exporters: [exporter("198.51.100.1", "pending", { name: "edge-router", pendingDroppedRecords: 18646 })] })
    expect(within(step("Router sending Flows")).getByLabelText("Done")).toBeTruthy()
    const approve = step("Router approved")
    expect(approve.textContent).toContain("edge-router is waiting")
    expect(approve.textContent).toContain("18,646")
    await userEvent.click(within(approve).getByRole("button", { name: "Approve" }))
    // It asks first: approving lets that address send data.
    const dialog = await screen.findByRole("alertdialog")
    expect(dialog.textContent).toContain("Approve 198.51.100.1?")
    expect(dialog.textContent).toContain("Only approve addresses you recognise")
    expect(dialog.textContent).toContain("as an Edge router, sorted by address")
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes("approve"))).toBe(false)
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }))
    await waitFor(() => {
      const call = fetchMock.mock.calls.find(([url]) => String(url).endsWith("/198.51.100.1/approve") || String(url).includes("approve"))
      expect(call?.[1].method).toBe("POST")
    })
    // The rest of the setup, the WAN Interface, continues on the router's page.
    await waitFor(() => expect(screen.getByLabelText("where").textContent).toBe("/sources/exporters/198.51.100.1?setup"))
  })

  it("isn't shown for a router that is already approved, even one with no WAN Interface marked", () => {
    renderBlock({
      exporters: [exporter("198.51.100.1", "approved", { name: "edge", classificationMode: "interface" })],
      wan: { "198.51.100.1": false },
    })
    expect(screen.queryByText("Getting started")).toBeNull()
    expect(screen.getByText(/has no WAN Interface marked/)).toBeTruthy()
  })

  it("marks the optional steps from live state", () => {
    renderBlock({ sources: [source("Home", "adguard", "ok")], channels: [channel("ops")] })
    expect(within(step("AdGuard Home added")).getByLabelText("Done")).toBeTruthy()
    expect(within(step("Channel added")).getByLabelText("Done")).toBeTruthy()
  })

  it("gives way to the all-clear line once setup is done", () => {
    renderBlock({ exporters: [exporter("198.51.100.1", "approved")] })
    expect(screen.queryByText("Getting started")).toBeNull()
    expect(screen.getByText("Everything is collecting normally.")).toBeTruthy()
  })

  it("is hidden for good once dismissed, and dismissing stores it on the server", async () => {
    const { unmount } = renderBlock({})
    await userEvent.click(screen.getByRole("button", { name: "Hide" }))
    await waitFor(() => expect(screen.queryByText("Getting started")).toBeNull())
    const put = fetchMock.mock.calls.find(([, init]) => init?.method === "PUT")
    expect(String(put?.[0])).toBe("/api/me/getting-started")
    expect(JSON.parse(put?.[1].body)).toEqual({ dismissed: true })
    unmount()
    // A new browser reads the stored flag: dismissed, so setup that isn't done still shows no checklist.
    renderBlock({ dismissed: true })
    expect(screen.queryByText("Getting started")).toBeNull()
  })
})

describe("Needs attention", () => {
  it("lays a row out for a phone: the status and the buttons on line one, the words under them at full width", () => {
    renderBlock({ dismissed: true, exporters: [exporter("198.51.100.1", "pending", { name: "edge-router" })] })
    const [row] = screen.getAllByRole("listitem")
    const words = within(row).getByText(/is waiting for approval/).closest("p")!
    const status = within(row).getByText("Waiting").parentElement!
    const buttons = within(row).getByRole("button", { name: "Approve" }).parentElement!
    // No fixed status column below sm, which pushed the buttons under it.
    expect(status.className.split(" ")).not.toContain("w-24")
    expect(status.className).toContain("sm:w-24")
    expect(words.className).toContain("max-sm:order-last")
    expect(words.className).toContain("max-sm:basis-full")
    expect(buttons.className).toContain("max-sm:ml-auto")
  })

  it("lists a row with its fix for every kind of problem", () => {
    renderBlock({
      dismissed: true,
      exporters: [
        exporter("198.51.100.1", "pending", { name: "edge-router", pendingDroppedRecords: 12 }),
        exporter("198.51.100.2", "approved", { name: "garage", classificationMode: "interface" }),
      ],
      wan: { "198.51.100.2": false },
      sources: [source("closet-switch", "snmp", "failing", "no answer"), source("Home", "adguard", "ok")],
      channels: [channel("gotify", { lastTest: { at: new Date().toISOString(), ok: false, diagnosis: { code: "unknown", raw: "connection refused" } } })],
      events: [event(1), event(2), event(3)],
    })
    const rows = screen.getAllByRole("listitem")
    expect(rows).toHaveLength(5)
    expect(rows[0].textContent).toContain("edge-router is waiting for approval")
    expect(within(rows[0]).getByRole("button", { name: "Approve" })).toBeTruthy()
    expect(rows[1].textContent).toContain("garage has no WAN Interface marked")
    expect(rows[2].textContent).toContain("closet-switch can't collect: no answer")
    expect(rows[3].textContent).toContain("Channel gotify can't deliver: connection refused")
    expect(within(rows[3]).getByRole("link", { name: "Open" }).getAttribute("href")).toBe("/notifications/channels")
    expect(rows[4].textContent).toContain("Phone bypassed AdGuard Home 3× to 3 addresses")
    expect(within(rows[4]).getByRole("link", { name: "See Activity" }).getAttribute("href")).toBe("/activity")
  })

  it("measures how long a router is silent by the server's clock, not the browser's", () => {
    // The browser is 20 minutes ahead of the server.
    const server = Date.now() - 20 * 60_000
    const ago = (minutes: number) => new Date(server - minutes * 60_000).toISOString()
    renderBlock({
      dismissed: true,
      serverNow: new Date(server).toISOString(),
      exporters: [
        exporter("198.51.100.1", "approved", { name: "edge-router", lastSeen: ago(1) }),
        exporter("198.51.100.2", "approved", { name: "garage", lastSeen: ago(7) }),
      ],
    })
    expect(screen.getByText("garage").closest("p")?.textContent).toMatch(/^garage sent its last Flows 7 min/)
    expect(screen.queryByText("edge-router")).toBeNull()
  })

  it("counts a Channel whose latest message failed, but not one that works again", () => {
    const failed = { channel: "a", channelName: "a", state: "failed" as const, attempts: 3, error: "timeout" }
    const sent = { channel: "b", channelName: "b", state: "sent" as const, attempts: 1 }
    renderBlock({
      dismissed: true,
      exporters: [exporter("198.51.100.1", "approved")],
      channels: [channel("a"), channel("b")],
      // Newest first: b failed once and then recovered; a's latest failed.
      events: [
        event(1, { kind: "new_device", deliveries: [failed, sent] }),
        event(2, { kind: "new_device", deliveries: [{ ...sent, channel: "a" }, { ...failed, channel: "b" }] }),
      ],
    })
    const text = screen.getAllByRole("listitem").map((li) => li.textContent)
    expect(text.some((t) => t?.includes("Channel a can't deliver: timeout"))).toBe(true)
    expect(text.some((t) => t?.includes("Channel b"))).toBe(false)
  })

  it("shows one all-clear line when nothing is wrong", () => {
    renderBlock({ dismissed: true, exporters: [exporter("198.51.100.1", "approved")], sources: [source("Home", "adguard", "ok")] })
    expect(screen.getByText("Everything is collecting normally.")).toBeTruthy()
    expect(screen.queryByText("Needs attention")).toBeNull()
  })

  it("is never all-clear while Flowmon can't be reached: one Unknown row says so", () => {
    renderBlock({ dismissed: true, exporters: [exporter("198.51.100.1", "approved")], sources: [source("Home", "adguard", "ok")], unreachable: true })
    expect(screen.queryByText("Everything is collecting normally.")).toBeNull()
    const rows = screen.getAllByRole("listitem")
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toMatch(/^UnknownCan't reach Flowmon, figures from \d\d:\d\d/)
  })

  it("reads the same notice for several Devices as one line", () => {
    const other = (n: number) => event(n, { subject: "02:00:00:00:00:02", title: "TV bypasses AdGuard Home" })
    renderBlock({
      dismissed: true,
      exporters: [exporter("198.51.100.1", "approved")],
      events: [event(1), event(2), event(3), other(4), other(5), other(6)],
    })
    const rows = screen.getAllByRole("listitem")
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain("DNS bypasses AdGuard Home: 6× from 2 Devices")
  })

  it("lists a RouterOS security notice and update, even with the RouterOS cards off, linking out to MikroTik", () => {
    renderBlock({
      dismissed: true,
      exporters: [exporter("198.51.100.1", "approved")],
      routeros: {
        devices: [
          {
            source: "s1",
            name: "edge-router",
            version: "7.12.1",
            released: "2023-11-17T00:00:00Z",
            seen: "",
            channel: "stable",
            latest: { version: "7.16.2", released: "2024-11-26T00:00:00Z", changelog: "https://mikrotik.com/download/changelogs?7.16.2" },
            updateAvailable: true,
          },
        ],
        notices: [{ title: "Winbox flaw", link: "https://mikrotik.com/supportsec/winbox", published: "2024-03-01T00:00:00Z", summary: "" }],
      },
    })
    const [notice, update] = screen.getAllByRole("listitem")
    expect(notice.textContent).toContain("SecurityA MikroTik security notice, “Winbox flaw”, came out after RouterOS 7.12.1, installed on edge-router.")
    const read = within(notice).getByRole("link", { name: "Read" })
    expect(read.getAttribute("href")).toBe("https://mikrotik.com/supportsec/winbox")
    expect(read.getAttribute("target")).toBe("_blank")
    expect(update.textContent).toContain("UpdateRouterOS 7.16.2 is out on stable, newer than the 7.12.1 on edge-router.")
    expect(within(update).getByRole("link", { name: "Changelog" }).getAttribute("href")).toBe("https://mikrotik.com/download/changelogs?7.16.2")
  })

  it("leaves events that happened fewer than three times out", () => {
    renderBlock({ dismissed: true, exporters: [exporter("198.51.100.1", "approved")], events: [event(1), event(2)] })
    expect(screen.getByText("Everything is collecting normally.")).toBeTruthy()
  })

  it("says nothing about being well while something it reads is still loading", () => {
    renderBlock({ dismissed: true, exporters: [exporter("198.51.100.1", "approved")], loading: ["events"] })
    expect(screen.queryByText("Everything is collecting normally.")).toBeNull()
  })

  it("says nothing about being well while the Interfaces of a router that sorts by Interface are loading", () => {
    renderBlock({
      dismissed: true,
      exporters: [exporter("198.51.100.1", "approved", { classificationMode: "interface" })],
      wan: { "198.51.100.1": false },
      loading: ["interfaces"],
    })
    expect(screen.queryByText("Everything is collecting normally.")).toBeNull()
  })

  it("says what it couldn't check, and why, instead of all is well", async () => {
    fetchMock.mockImplementation(async (url: string) =>
      String(url).includes("/api/notifications/attention") ? new Response('{"error":"notifications are not available"}', { status: 503 }) : new Response("{}", { status: 200 }),
    )
    renderBlock({ dismissed: true, exporters: [exporter("198.51.100.1", "approved")], loading: ["events"] })
    expect(await screen.findByText(/Couldn't check the Events of the last day/)).toBeTruthy()
    expect(screen.getByText(/notifications are not available/)).toBeTruthy()
    expect(screen.queryByText("Everything is collecting normally.")).toBeNull()
  })

  it("lists Flows that stopped, and a router gone silent, with the all-clear off", () => {
    renderBlock({
      dismissed: true,
      exporters: [exporter("198.51.100.1", "approved", { name: "edge", lastSeen: new Date(Date.now() - 20 * 60_000).toISOString() })],
      collection: { quiet: true, lastFlow: new Date(Date.now() - 20 * 60_000).toISOString(), lastFlowFrom: "198.51.100.1" },
    })
    const rows = screen.getAllByRole("listitem")
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain("No Flows are arriving")
    expect(screen.queryByText("Everything is collecting normally.")).toBeNull()
  })

  it("lists one silent router on its own when the others still send", () => {
    renderBlock({
      dismissed: true,
      exporters: [
        exporter("198.51.100.1", "approved", { name: "edge" }),
        exporter("198.51.100.2", "approved", { name: "garage", lastSeen: new Date(Date.now() - 20 * 60_000).toISOString() }),
      ],
    })
    const rows = screen.getAllByRole("listitem")
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain("garage sent its last Flows")
  })
})
