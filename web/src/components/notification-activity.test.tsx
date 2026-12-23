// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { ActivityFeed } from "@/components/notification-activity"
import type { NotificationEventWire } from "@/lib/api"

/** An Event as the server sends it. */
const event = (n: number, over: Partial<NotificationEventWire> = {}): NotificationEventWire => ({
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

let events = [
  event(1),
  event(2),
  event(3),
  event(4, { rule: "source_unhealthy", kind: "unhealthy", kindLabel: "Data Source failing", subject: "s1", title: "Old AP is failing", body: "Port clash" }),
]

const all = events
const requested: string[] = []

const clash = "listen udp :5514: bind: address already in use"
let sources: unknown[] = []
/** Devices by MAC, as /api/devices/<mac> answers. */
let devices: Record<string, unknown> = {}
let hostNames: Record<string, unknown> = {}
let rules: unknown[] = []
/** The mutes in effect, as the server keeps them. */
let mutes: { subject: string; until: null; created: string }[] = []

/** What the server does with `problems`, `limit` and `offset`. */
function serve(url: string) {
  const q = new URL(url, "http://x").searchParams
  const matching = q.get("problems") === "1" ? events.filter((e) => e.kind === "unhealthy" || e.deliveries.some((d) => d.state === "failed")) : events
  const offset = Number(q.get("offset") ?? 0)
  return { events: matching.slice(offset, offset + Number(q.get("limit") ?? 50)), total: matching.length }
}

beforeEach(() => {
  events = all
  requested.length = 0
  sources = []
  devices = {}
  hostNames = {}
  rules = []
  mutes = []
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200 })
      if (url.includes("/api/notifications/events")) {
        requested.push(url)
        return json(serve(url))
      }
      if (url.includes("/rules")) return json(rules)
      if (url.includes("/mutes")) {
        if (init?.method === "POST") mutes = [...mutes, { subject: JSON.parse(String(init.body)).subject, until: null, created: "2026-01-01T00:00:00Z" }]
        if (init?.method === "DELETE") {
          mutes = mutes.filter((m) => m.subject !== decodeURIComponent(url.split("/mutes/")[1]))
          return new Response(null, { status: 204 })
        }
        return json(init?.method === "POST" ? mutes[mutes.length - 1] : mutes)
      }
      if (url.startsWith("/api/sources")) return json({ kinds: [], sources })
      if (url.startsWith("/api/devices/")) {
        const device = devices[decodeURIComponent(url.slice("/api/devices/".length))]
        return device ? json(device) : new Response("{}", { status: 404 })
      }
      if (url.startsWith("/api/host-names")) return json({ names: hostNames })
      return json({ labels: {} })
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderActivity(at = "/activity") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["session"], { username: "ann", permissions: ["read", "notifications:mute"] })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>
        <ConfirmProvider>
          <ActivityFeed />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return client
}

/** An Event's row, by its title; closed rows hide what is in them. */
const row = (name: string | RegExp) => screen.findByRole("button", { name })
async function open(name: string | RegExp) {
  const trigger = await row(name)
  if (trigger.getAttribute("aria-expanded") !== "true") await userEvent.click(trigger)
  return trigger.closest<HTMLElement>("[data-slot=collapsible]")!
}

describe("Activity", () => {
  it("groups repeats of one Rule and subject into a row that opens to a row for each", async () => {
    renderActivity()
    const group = await row(/Phone bypassed AdGuard Home 3× to 3 addresses/)
    expect(group.getAttribute("aria-expanded")).toBe("false")
    await userEvent.click(group)
    expect(screen.getAllByRole("button", { name: "Phone bypasses AdGuard Home" })).toHaveLength(3)
    expect(screen.queryByText(/sent DNS to 198.51.100.2/)).toBeNull()
    await userEvent.click(screen.getAllByRole("button", { name: "Phone bypasses AdGuard Home" })[1])
    expect(screen.getByText(/sent DNS to 198.51.100.2/)).toBeTruthy()
    // The failing Data Source is one Event, so it is a row of its own.
    expect(await row("Old AP is failing")).toBeTruthy()
  })

  it("shows an Event as a closed row: its title, its kind and time, and a dot per Channel", async () => {
    events = [
      event(5, {
        title: "Laptop bypasses AdGuard Home",
        deliveries: [
          { channel: "c1", channelName: "Gotify", state: "sent", attempts: 1, sentAt: new Date().toISOString() },
          { channel: "c2", channelName: "Hook", state: "failed", attempts: 4, error: "sink says no" },
        ],
      }),
    ]
    renderActivity()
    const trigger = await row("Laptop bypasses AdGuard Home")
    expect(trigger.getAttribute("aria-expanded")).toBe("false")
    // What the row says while closed: kind, time and what became of the message.
    const said = trigger.getAttribute("aria-describedby")!.split(" ").map((id) => document.getElementById(id)!.textContent).join(" | ")
    expect(said).toBe("DNS bypasses AdGuard Home · 5 minutes ago | 1 failed")
    const dots = within(trigger).getByText("1 failed").previousElementSibling!
    expect(dots.children).toHaveLength(2)
    expect(screen.queryByText(/sent DNS to/)).toBeNull()
    expect(screen.queryByText("Gotify")).toBeNull()
  })

  const delivery = (state: "sent" | "failed" | "pending" | "suppressed", n: number) => ({ channel: `c${n}`, channelName: `Channel ${n}`, state, attempts: 1 })
  it.each([
    ["2 failed", ["sent", "failed", "pending", "suppressed", "failed"]],
    ["Waiting", ["sent", "pending", "suppressed"]],
    ["Not sent", ["suppressed", "suppressed"]],
    ["No Channel", []],
    ["Sent", ["sent", "suppressed"]],
  ] as const)("sums up what became of the messages as %s: failures first, then any still waiting", async (word, states) => {
    events = [event(5, { title: "Laptop bypasses AdGuard Home", deliveries: states.map(delivery) })]
    renderActivity()
    const trigger = await row("Laptop bypasses AdGuard Home")
    expect(within(trigger).getByText(word)).toBeTruthy()
  })

  it("opens to the message and each delivery", async () => {
    events = [event(1, { deliveries: [{ channel: "c1", channelName: "Gotify", state: "sent", attempts: 1, sentAt: new Date().toISOString() }] })]
    renderActivity()
    const opened = await open("Phone bypasses AdGuard Home")
    expect(within(opened).getByText(/Phone sent DNS to 198.51.100.1 instead of AdGuard Home/)).toBeTruthy()
    const deliveries = within(opened).getByRole("list", { name: "Deliveries" })
    expect(deliveries.textContent).toContain("Gotify sent")
  })

  it("keeps only the problems with the filter on", async () => {
    renderActivity()
    await row("Old AP is failing")
    await userEvent.click(screen.getByRole("switch", { name: "Problems only" }))
    expect(screen.getByText("Old AP is failing")).toBeTruthy()
    expect(screen.queryByText(/bypassed AdGuard Home/)).toBeNull()
  })

  it("asks the server for the problems, not the newest page filtered here", async () => {
    renderActivity()
    await row("Old AP is failing")
    await userEvent.click(screen.getByRole("switch", { name: "Problems only" }))
    await screen.findByText("1 of 1 problems")
    expect(requested.at(-1)).toContain("problems=1")
  })

  it("pages past the API's limit with an offset", async () => {
    events = Array.from({ length: 450 }, (_, i) => event(i + 1, { subject: `02:00:00:00:00:${i}`, title: `Event ${i + 1}` }))
    renderActivity()
    await screen.findByText("200 of 450")
    await userEvent.click(screen.getByRole("button", { name: "Show more" }))
    await screen.findByText("400 of 450")
    expect(requested.at(-1)).toContain("offset=200")
    await userEvent.click(screen.getByRole("button", { name: "Show more" }))
    await screen.findByText("450 of 450")
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull()
  })

  it("keeps an open group open, with focus, when a new Event joins it", async () => {
    const client = renderActivity()
    const group = await screen.findByRole("button", { name: /Phone bypassed AdGuard Home 3× to 3 addresses/ })
    await userEvent.click(group)
    group.focus()
    events = [event(0), ...all]
    await act(() => client.invalidateQueries({ queryKey: ["notification-events"] }))
    const grown = await screen.findByRole("button", { name: /Phone bypassed AdGuard Home 4× to 4 addresses/ })
    expect(grown).toBe(group)
    expect(grown.getAttribute("aria-expanded")).toBe("true")
    expect(document.activeElement).toBe(grown)
  })

  it("says a failing Data Source's error as its diagnosis while the source still fails with it", async () => {
    const health = { state: "failing", since: "", error: clash, diagnosis: { code: "port_in_use", params: { proto: "udp", port: "5514" }, raw: clash } }
    sources = [{ id: "s1", kind: "syslog", name: "Old AP", enabled: true, settings: {}, health }]
    events = [event(1, { rule: "source_unhealthy", kind: "unhealthy", subject: "s1", title: "Old AP is failing", body: `Syslog source "Old AP" can't be read: ${clash}` })]
    renderActivity()
    await open("Old AP is failing")
    expect(await screen.findByText(`Syslog source "Old AP" can't be read.`)).toBeTruthy()
    expect(screen.getByRole("group", { name: "UDP port 5514 is already in use" })).toBeTruthy()
    // The raw error is still there, behind Technical details.
    expect(screen.getByText(clash).closest("details")).toBeTruthy()
  })

  it("keeps the message as it was once the source fails with another error", async () => {
    sources = [{ id: "s1", kind: "syslog", name: "Old AP", enabled: true, settings: {}, health: { state: "failing", since: "", error: "timeout", diagnosis: { code: "timeout", raw: "timeout" } } }]
    events = [event(1, { rule: "source_unhealthy", kind: "unhealthy", subject: "s1", title: "Old AP is failing", body: `Syslog source "Old AP" can't be read: ${clash}` })]
    renderActivity()
    await open("Old AP is failing")
    expect(await screen.findByText(`Syslog source "Old AP" can't be read: ${clash}`)).toBeTruthy()
    expect(screen.queryByRole("group")).toBeNull()
  })

  it("says the diagnosis logged with the Event after the source is healthy again", async () => {
    sources = [{ id: "s1", kind: "syslog", name: "Old AP", enabled: true, settings: {}, health: { state: "ok", since: "" } }]
    const diagnosis = { code: "port_in_use" as const, params: { proto: "udp", port: "5514" }, raw: clash }
    events = [event(1, { rule: "source_unhealthy", kind: "unhealthy", subject: "s1", title: "Old AP is failing", body: `Syslog source "Old AP" can't be read: ${clash}`, diagnosis })]
    renderActivity()
    await open("Old AP is failing")
    expect(await screen.findByText(`Syslog source "Old AP" can't be read.`)).toBeTruthy()
    expect(screen.getByRole("group", { name: "UDP port 5514 is already in use" })).toBeTruthy()
  })

  it("says that the Rule is off when there is nothing to show", async () => {
    const rule = (id: string, name: string, enabled: boolean) => ({ id, name, enabled, kinds: [{ kind: id, label: name }] })
    events = []
    rules = [rule("bypass", "DNS that bypasses AdGuard Home", false), rule("new_device", "New Device", true)]
    renderActivity("/activity?kind=bypass")
    expect(await screen.findByText(/The Rule "DNS that bypasses AdGuard Home" is off, so Flowmon records nothing new here/)).toBeTruthy()
    cleanup()
    renderActivity()
    expect(await screen.findByText("Nothing recorded")).toBeTruthy()
    expect(screen.queryByText(/is off/)).toBeNull()
    cleanup()
    rules = [rule("bypass", "DNS that bypasses AdGuard Home", false)]
    renderActivity()
    expect(await screen.findByText(/Every Rule is off/)).toBeTruthy()
  })

  it("says what keeps a Rule from recording anything when there is nothing to show", async () => {
    const rule = (id: string, name: string, over: object) => ({ id, name, enabled: true, kinds: [{ kind: id, label: name }], ...over })
    const problem = 'The address of the AdGuard Home source "Old" hasn\'t been found yet, so bypasses aren\'t reported until it is.'
    events = []
    rules = [rule("bypass", "DNS that bypasses AdGuard Home", { problem }), rule("new_device", "New Device", {}), rule("line_busy", "Line busy", { enabled: false, problem: "No WAN." })]
    renderActivity("/activity?kind=bypass")
    expect(await screen.findByText(new RegExp(problem))).toBeTruthy()
    cleanup()
    renderActivity()
    expect(await screen.findByText(new RegExp(problem))).toBeTruthy()
    expect(screen.queryByText(/No WAN/)).toBeNull()
    cleanup()
    renderActivity("/activity?kind=new_device")
    expect(await screen.findByText("Nothing recorded")).toBeTruthy()
    expect(screen.queryByText(new RegExp(problem))).toBeNull()
  })

  it("mutes and unmutes a Local Host without a known MAC from its bypass", async () => {
    const host = "2001:db8::44"
    events = [
      event(1, { subject: host, title: `${host} bypasses AdGuard Home` }),
      event(2, { rule: "source_unhealthy", kind: "unhealthy", subject: "s1", title: "Old AP is failing" }),
    ]
    renderActivity()
    const user = userEvent.setup()
    const item = await open(new RegExp(`^${host} bypasses`))
    await user.click(await within(item).findByRole("button", { name: `Mute ${host}` }))
    await user.click(await screen.findByRole("menuitem", { name: "Until I unmute it" }))
    const unmute = await within(item).findByRole("button", { name: `Unmute ${host}` })
    expect(mutes.map((m) => m.subject)).toEqual([host])
    await user.click(unmute)
    expect(await within(item).findByRole("button", { name: `Mute ${host}` })).toBeTruthy()
    expect(mutes).toEqual([])
    expect(within(await open(/^Old AP/)).queryByRole("button", { name: /^Mute/ })).toBeNull()
  })

  it("says that another address of the network was reported", async () => {
    events = [event(1, { subject: "2001:db8::44", title: "A host bypasses", deliveries: [{ channel: "c", channelName: "Ops", state: "suppressed", attempts: 0, reason: "network" }] })]
    renderActivity()
    expect((await open(/^A host bypasses/)).textContent).toContain("not sent: its IPv6 network had a message in the last 24 hours")
  })

  it("finds the diagnosis of an error of several lines, which the message has on one", async () => {
    const page = "AdGuard Home answered 502 Bad Gateway to status: <html>\r\n<head></head>\r\n"
    sources = []
    const diagnosis = { code: "unknown" as const, raw: page }
    events = [event(1, { rule: "source_unhealthy", kind: "unhealthy", subject: "s1", title: "Home is failing", body: `AdGuard Home source "Home" can't be read: AdGuard Home answered 502 Bad Gateway to status: <html> <head></head>`, diagnosis })]
    renderActivity()
    await open("Home is failing")
    expect(await screen.findByText(`AdGuard Home source "Home" can't be read.`)).toBeTruthy()
  })

  it("says why a delivery failed in words, and the raw text for an error it can't read", async () => {
    const refused = "Post \"http://192.0.2.9/hook\": dial tcp 192.0.2.9:80: connect: connection refused"
    events = [
      event(1, {
        deliveries: [
          { channel: "c1", channelName: "Hook", state: "failed", attempts: 4, error: refused, diagnosis: { code: "connection_refused", params: { host: "192.0.2.9", port: "80" }, raw: refused } },
          { channel: "c2", channelName: "Old", state: "failed", attempts: 4, error: "sink says no" },
        ],
      }),
    ]
    renderActivity()
    expect(await row("Phone bypasses AdGuard Home")).toBeTruthy()
    expect(screen.getByText("2 failed")).toBeTruthy()
    await open("Phone bypasses AdGuard Home")
    expect(await screen.findByText("Nothing answers at 192.0.2.9:80")).toBeTruthy()
    expect(screen.getByText("sink says no")).toBeTruthy()
    expect(screen.queryByText(refused)).toBeNull()
  })

  it("names a Device as every page does: the address first when the name is only the vendor's guess", async () => {
    const mac = "02:00:00:00:00:07"
    devices = { [mac]: { mac, vendor: "Espressif", addresses: [{ address: "192.168.88.51", firstSeen: "", lastSeen: "" }] } }
    hostNames = { "192.168.88.51": { status: "none", device: { mac, vendor: "Espressif" } } }
    events = [event(1, { subject: mac, link: { label: "Device", path: `/devices/${mac}` } })]
    renderActivity()
    await open("Phone bypasses AdGuard Home")
    const link = await screen.findByRole("link", { name: /^192\.168\.88\.51 Espressif device$/ })
    expect(link.getAttribute("href")).toBe(`/devices/${mac}`)
  })

  it("names an unnamed Device in the title and message as every page does, not as '<vendor> <MAC>'", async () => {
    const mac = "02:00:00:00:00:07"
    devices = { [mac]: { mac, vendor: "Espressif", addresses: [{ address: "192.168.88.51", firstSeen: "", lastSeen: "" }] } }
    hostNames = { "192.168.88.51": { status: "none", device: { mac, vendor: "Espressif" } } }
    events = [
      event(1, {
        rule: "new_device",
        kind: "new",
        kindLabel: "New Device",
        subject: mac,
        title: `New Device: Espressif ${mac}`,
        body: `Espressif ${mac} appeared on your network with the address 192.168.88.51.`,
      }),
    ]
    renderActivity()
    const opened = await open("New Device: 192.168.88.51 Espressif device")
    expect(within(opened).getByText(/appeared on your network/).textContent).toBe(
      "192.168.88.51 Espressif device appeared on your network with the address 192.168.88.51.",
    )
    expect(screen.queryByText(new RegExp(`Espressif ${mac}`))).toBeNull()
  })
})
