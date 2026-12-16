// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { NeedsAttention } from "@/components/needs-attention"
import type { Channel, DataSource, ExporterStatus, NotificationEvent } from "@/lib/api"
import { useSetupMode } from "@/lib/attention"

const exporter = (address: string, approval: ExporterStatus["approval"], over: Partial<ExporterStatus> = {}) =>
  ({
    address,
    approval,
    name: "",
    role: "edge",
    classificationMode: "address",
    pendingDroppedRecords: 0,
    templates: [],
    ...over,
  }) as ExporterStatus

const source = (name: string, kind: string, state: DataSource["health"]["state"], error?: string) =>
  ({ id: name, name, kind, settings: {}, health: { state, error } }) as unknown as DataSource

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
}

function Block() {
  return <NeedsAttention mode={useSetupMode()} />
}

function renderBlock({ exporters = [], sources = [], channels = [], events = [], dismissed = false, wan = {} }: World) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["exporters"], { exporters, listeners: [{ address: "0.0.0.0:2055" }] })
  client.setQueryData(["sources"], { kinds: [], sources })
  client.setQueryData(["notification-channels"], channels)
  client.setQueryData(["notification-events", "attention"], { events, total: events.length })
  client.setQueryData(["getting-started"], { dismissed })
  client.setQueryData(["session"], { username: "test", permissions: ["read", "exporters:write", "preferences:write"] })
  for (const [address, hasWan] of Object.entries(wan)) {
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
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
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
    expect(step("Router sending Flows").textContent).toContain("0.0.0.0:2055")
    expect(within(step("Admin account created")).getByLabelText("Done")).toBeTruthy()
    expect(within(step("Router approved")).getByLabelText("Not yet")).toBeTruthy()
  })

  it("names the waiting router, its dropped Flows and an Approve button", async () => {
    renderBlock({ exporters: [exporter("198.51.100.1", "pending", { name: "edge-router", pendingDroppedRecords: 18646 })] })
    expect(within(step("Router sending Flows")).getByLabelText("Done")).toBeTruthy()
    const approve = step("Router approved")
    expect(approve.textContent).toContain("edge-router is waiting")
    expect(approve.textContent).toContain("18,646")
    await userEvent.click(within(approve).getByRole("button", { name: "Approve" }))
    await waitFor(() => {
      const call = fetchMock.mock.calls.find(([url]) => String(url).endsWith("/198.51.100.1/approve") || String(url).includes("approve"))
      expect(call?.[1].method).toBe("POST")
    })
  })

  it("asks for the WAN Interface of an approved router that sorts by Interface and has none", () => {
    renderBlock({
      exporters: [exporter("198.51.100.1", "approved", { name: "edge", classificationMode: "interface" })],
      wan: { "198.51.100.1": false },
    })
    expect(within(step("Router approved")).getByLabelText("Done")).toBeTruthy()
    expect(step("WAN Interface marked").textContent).toContain("Mark which Interface of edge")
    expect(within(step("WAN Interface marked")).getByRole("link", { name: "Mark it" }).getAttribute("href")).toBe(
      "/sources#exporter-198.51.100.1",
    )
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
  it("lists a row with its fix for every kind of problem", () => {
    renderBlock({
      dismissed: true,
      exporters: [
        exporter("198.51.100.1", "pending", { name: "edge-router", pendingDroppedRecords: 12 }),
        exporter("198.51.100.2", "approved", { name: "garage", classificationMode: "interface" }),
      ],
      wan: { "198.51.100.2": false },
      sources: [source("closet-switch", "snmp", "failing", "no answer"), source("Home", "adguard", "ok")],
      channels: [channel("gotify", { lastTest: { at: new Date().toISOString(), ok: false, message: "connection refused" } })],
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
    expect(within(rows[4]).getByRole("link", { name: "See Activity" }).getAttribute("href")).toBe("/notifications/activity")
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

  it("leaves events that happened fewer than three times out", () => {
    renderBlock({ dismissed: true, exporters: [exporter("198.51.100.1", "approved")], events: [event(1), event(2)] })
    expect(screen.getByText("Everything is collecting normally.")).toBeTruthy()
  })
})
