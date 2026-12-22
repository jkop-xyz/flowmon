// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { ChannelsTab } from "@/components/notification-channels"
import { ReportsTab } from "@/components/notification-reports"
import { Toaster } from "@/components/toaster"
import type { ChannelWire as Channel, NotificationEvent, Report } from "@/lib/api"
import { createQueryClient } from "@/lib/query-client"
import { toast } from "@/lib/toast"
import { digestOf } from "@/test/event-digest"

const fetchMock = vi.fn()
beforeEach(() => {
  fetchMock.mockReset()
  vi.stubGlobal("fetch", fetchMock)
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
  }))
})
afterEach(() => {
  cleanup()
  toast.clear()
  vi.unstubAllGlobals()
})

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })
const hourAgo = () => new Date(Date.now() - 3600_000).toISOString()
const minuteAgo = () => new Date(Date.now() - 60_000).toISOString()

const channel = (id: string, more: Partial<Channel> = {}): Channel => ({
  id,
  kind: "ntfy",
  kindName: "ntfy",
  name: id,
  enabled: true,
  settings: { url: `https://ntfy.example.net/${id}` },
  secretsSet: [],
  created: "",
  updated: "",
  ...more,
})

const report = (id: string, name: string, more: Partial<Report> = {}): Report => ({
  id,
  name,
  enabled: true,
  frequency: "weekly",
  weekday: 1,
  at: "08:00",
  sections: ["wan"],
  recipients: ["ops"],
  title: "",
  intro: "",
  schedule: "Every Monday at 08:00",
  created: "",
  ...more,
})

type World = { channels: Channel[]; reports?: Report[]; events?: unknown[]; permissions?: string[] }

function server({
  channels,
  reports = [],
  events = [],
  permissions = ["read", "channels:write", "rules:write"],
}: World) {
  const puts: { url: string; body: unknown }[] = []
  fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
    if (init?.method === "PUT") {
      const body = JSON.parse(init.body as string)
      puts.push({ url, body })
      return json({ ...channels[0], ...body })
    }
    if (url === "/api/auth/session") return json({ user: { username: "me", role: "admin", permissions } })
    if (url === "/api/notifications/channels") return json(channels)
    if (url === "/api/notifications/kinds") return json([])
    if (url === "/api/notifications/rules")
      return json([
        { id: "r1", name: "Line busy", recipients: ["ops"] },
        { id: "r2", name: "New Device", recipients: ["ops", "home"] },
      ])
    if (url === "/api/notifications/reports") return json(reports)
    if (url === "/api/notifications/attention") return json(digestOf(events as NotificationEvent[]))
    if (url === "/api/settings") return json({ publicUrl: { value: "https://flowmon.example.net" } })
    if (url === "/api/notifications/user-email") return json({ channel: "" })
    return json([])
  })
  return puts
}

function renderTab(tab: React.ReactNode) {
  return render(
    <QueryClientProvider client={createQueryClient()}>
      <MemoryRouter>
        <ConfirmProvider>
          {tab}
          <Toaster />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const row = (name: string) => screen.findByRole("button", { name })
const isOpen = async (name: string) => (await row(name)).getAttribute("aria-expanded") === "true"
const summary = async (name: string) =>
  (await row(name))
    .getAttribute("aria-describedby")!
    .split(" ")
    .map((id) => document.getElementById(id)?.textContent)
    .join(" ")

describe("the Channels tab", () => {
  it("shows each Channel as a closed row with its kind, last test and who uses it", async () => {
    server({ channels: [channel("ops", { lastTest: { at: hourAgo(), ok: true, message: "Sent." } }), channel("home")] })
    renderTab(<ChannelsTab />)
    expect(await isOpen("ops")).toBe(false)
    await waitFor(async () => expect(await summary("ops")).toMatch(/Test sent.*ntfy · used by 2 Rules/))
    expect(await summary("home")).toMatch(/Not tested · ntfy · used by 1 Rule$/)
  })

  it("opens by itself at the diagnosis when its last test failed", async () => {
    server({
      channels: [
        channel("ops", { lastTest: { at: hourAgo(), ok: false, message: "dial tcp: connection refused" } }),
        channel("home"),
      ],
    })
    renderTab(<ChannelsTab />)
    expect(await isOpen("ops")).toBe(true)
    expect(await isOpen("home")).toBe(false)
    expect(await summary("ops")).toMatch(/Test failed/)
    expect(screen.getByText(/Test failed ·/)).toBeTruthy()
  })

  it("opens by itself when a message failed after a good test", async () => {
    server({
      channels: [channel("ops", { lastTest: { at: hourAgo(), ok: true, message: "Sent." } })],
      events: [
        {
          id: "e1",
          time: minuteAgo(),
          rule: "r1",
          deliveries: [{ channel: "ops", state: "failed", error: "HTTP 500" }],
        },
      ],
    })
    renderTab(<ChannelsTab />)
    await waitFor(async () => expect(await isOpen("ops")).toBe(true))
    expect(await summary("ops")).toMatch(/Last send failed/)
    expect(screen.getByText(/Last message failed/)).toBeTruthy()
  })

  it("turns a Channel off from its closed row", async () => {
    const puts = server({ channels: [channel("ops")] })
    renderTab(<ChannelsTab />)
    await userEvent.click(await screen.findByRole("switch", { name: "ops is on" }))
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0]).toMatchObject({ url: "/api/notifications/channels/ops", body: { enabled: false } })
    expect(await isOpen("ops")).toBe(false)
  })

  it("shows a viewer the rows without a switch, an address or buttons", async () => {
    server({ channels: [channel("ops", { failing: true, testedAt: hourAgo() })], permissions: ["read"] })
    renderTab(<ChannelsTab />)
    expect(await isOpen("ops")).toBe(true)
    expect(screen.queryByRole("switch")).toBeNull()
    expect(screen.queryByRole("button", { name: "Send test" })).toBeNull()
    expect(screen.queryByText(/ntfy\.example\.net/)).toBeNull()
  })
})

describe("the Reports tab", () => {
  it("shows a Report's schedule and recipients on its closed row", async () => {
    server({ channels: [channel("ops")], reports: [report("w", "Weekly")] })
    renderTab(<ReportsTab />)
    expect(await isOpen("Weekly")).toBe(false)
    expect(await summary("Weekly")).toBe("Every Monday at 08:00 · ops")
  })

  it("opens by itself when its last send failed, showing what failed", async () => {
    server({
      channels: [channel("ops")],
      reports: [
        report("w", "Weekly", {
          lastRun: {
            from: hourAgo(),
            to: minuteAgo(),
            started: minuteAgo(),
            items: [
              { channel: "ops", channelName: "ops", state: "failed", attempts: 3, error: "HTTP 403", diagnosis: { code: "credentials_rejected", raw: "HTTP 403" } },
              { channel: "hook", channelName: "hook", state: "pending", attempts: 1, error: "HTTP 500", diagnosis: { code: "unknown", raw: "HTTP 500" } },
              { channel: "mail", channelName: "alice via mail", state: "suppressed", attempts: 1, error: "the user is disabled" },
            ],
          },
        }),
        report("d", "Daily", { schedule: "Every day at 07:00" }),
      ],
    })
    renderTab(<ReportsTab />)
    expect(await isOpen("Weekly")).toBe(true)
    expect(await isOpen("Daily")).toBe(false)
    expect(await summary("Weekly")).toMatch(/^Last send failed/)
    const open = (await row("Weekly")).closest('[data-slot="collapsible"]') as HTMLElement
    // What failed says why in words; an error with none shows its text, and a held-back message its reason.
    const lines = within(open).getAllByRole("listitem").map((li) => li.textContent)
    expect(lines).toEqual(["ops: failed. The login was refused", "hook: will try again. HTTP 500", "alice via mail: not sent, the user is disabled"])
  })

  it("opens by itself when it sends to nobody", async () => {
    server({ channels: [channel("ops")], reports: [report("w", "Weekly", { recipients: [] })] })
    renderTab(<ReportsTab />)
    expect(await isOpen("Weekly")).toBe(true)
    expect(await summary("Weekly")).toMatch(/^Sends to nobody/)
  })
})
