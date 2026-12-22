// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { RulesTab } from "@/components/notification-rules"
import { Toaster } from "@/components/toaster"
import type { NotificationRule } from "@/lib/api"
import { createQueryClient } from "@/lib/query-client"
import { toast } from "@/lib/toast"

const fetchMock = vi.fn()
const scrolled = vi.fn()
beforeEach(() => {
  fetchMock.mockReset()
  scrolled.mockReset()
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
  Element.prototype.scrollIntoView = function () {
    scrolled(this)
  }
})
afterEach(() => {
  cleanup()
  toast.clear()
  vi.unstubAllGlobals()
})

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })
const channel = (id: string, enabled = true) => ({
  id,
  kind: "ntfy",
  kindName: "ntfy",
  name: id,
  enabled,
  settings: {},
  secretsSet: [],
  created: "",
  updated: "",
})
const rule = (id: string, name: string, more: Partial<NotificationRule> = {}): NotificationRule => ({
  id,
  template: "t",
  name,
  sentence: `${name}, in words.`,
  kinds: [],
  builtin: true,
  enabled: true,
  recipients: ["alpha"],
  cooldownSeconds: 600,
  batches: false,
  params: [],
  lastFired: null,
  ...more,
})

/** A server that keeps the Rules it is told about. */
function server(rules: NotificationRule[], permissions = ["read", "rules:write", "settings:write"], users: unknown[] = []) {
  const state = { rules, puts: [] as { url: string; body: unknown }[] }
  fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? "GET"
    if (method === "PUT") {
      const body = JSON.parse(init!.body as string)
      state.puts.push({ url, body })
      const id = decodeURIComponent(url.split("/").pop()!)
      state.rules = state.rules.map((r) => (r.id === id ? { ...r, ...body } : r))
      return json(state.rules.find((r) => r.id === id))
    }
    if (method === "POST" && url === "/api/notifications/rules") {
      const made = rule("r-new", "Device seen", {
        builtin: false,
        recipients: JSON.parse(init!.body as string).recipients,
      })
      state.rules = [...state.rules, made]
      return json(made)
    }
    if (url === "/api/auth/session") return json({ user: { username: "me", role: "admin", permissions } })
    if (url === "/api/notifications/rules") return json(state.rules)
    if (url === "/api/notifications/channels")
      return json([channel("alpha"), channel("beta"), channel("gamma"), channel("muted", false)])
    if (url === "/api/notifications/templates")
      return json([{ id: "seen", name: "Device seen", sentence: "When a Device is seen.", params: [] }])
    if (url === "/api/settings") return json({ learningDays: 7 })
    if (url === "/api/notifications/users") return json(users)
    if (url === "/api/me/notifications")
      return json({
        id: "u1",
        username: "me",
        email: { address: "", use: false, available: false },
        mutedRules: [],
        channels: [],
        kinds: [],
      })
    return json([])
  })
  return state
}

function renderTab() {
  return render(
    <QueryClientProvider client={createQueryClient()}>
      <MemoryRouter>
        <ConfirmProvider>
          <RulesTab />
          <Toaster />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

/** A Rule's row, named by its condition, then its kind. */
const row = (name: string) => screen.findByRole("button", { name: `${name}, in words. ${name}` })
const isOpen = async (name: string) => (await row(name)).getAttribute("aria-expanded") === "true"

describe("the Rules tab", () => {
  it("shows each Rule as a closed row, saying whom it tells and when it fired", async () => {
    server([
      rule("r1", "New ASN Owner", { recipients: ["alpha", "beta", "gamma"] }),
      rule("r2", "Line busy", { lastFired: new Date().toISOString() }),
    ])
    renderTab()
    expect(await isOpen("New ASN Owner")).toBe(false)
    expect(await isOpen("Line busy")).toBe(false)
    expect(within(await row("New ASN Owner")).getByText(/alpha, beta \+1/).textContent).toContain("never fired")
    expect(within(await row("Line busy")).getByText(/^alpha/).textContent).toContain("fired")
    expect(screen.queryByRole("group", { name: "Tell" })).toBeNull()
  })

  it("titles a closed row with its condition, so two Rules of one kind tell apart", async () => {
    server([
      rule("r1", "Traffic over a limit", { sentence: "When any Device downloads more than 50 MB in 1 hour" }),
      rule("r2", "Traffic over a limit", { sentence: "When the TV uploads more than 1 GB in 1 day" }),
    ])
    renderTab()
    const first = await screen.findByRole("button", { name: "When any Device downloads more than 50 MB in 1 hour Traffic over a limit" })
    expect(screen.getByRole("button", { name: "When the TV uploads more than 1 GB in 1 day Traffic over a limit" })).toBeTruthy()
    // Cut to one line, the whole condition is in the title on hover.
    expect(within(first).getByTitle("When any Device downloads more than 50 MB in 1 hour · Traffic over a limit")).toBeTruthy()
    expect(first.getAttribute("aria-expanded")).toBe("false")
  })

  it("says once at the top, not in each Rule, that a user picked can't be reached, and links your Profile", async () => {
    const me = { id: "u1", username: "me", disabled: false, readsLogs: true, problem: "the user has no notification settings" }
    server([rule("r1", "New ASN Owner", { recipients: ["user:u1"] }), rule("r2", "Line busy", { recipients: ["user:u1"] })], undefined, [me])
    renderTab()
    const note = await screen.findByRole("note")
    expect(note.textContent).toContain("me can't be reached yet, so they get nothing from the Rules that tell them.")
    expect(within(note).getByRole("link", { name: "your Profile" }).getAttribute("href")).toBe("/profile")
    // Both Rules tell nobody, so both are open; neither says it again.
    await waitFor(async () => expect(await isOpen("New ASN Owner")).toBe(true))
    expect(screen.getAllByText(/can't be reached yet, so/)).toHaveLength(1)
    expect(screen.getAllByRole("button", { name: /^me ?\(can't be reached yet\)$/ })).toHaveLength(2)
  })

  it("puts the Learning period first, as a row that shows its days", async () => {
    server([rule("r1", "New ASN Owner")])
    renderTab()
    const learning = await screen.findByRole("button", { name: "Learning period" })
    expect(await within(learning).findByText("7 days")).toBeTruthy()
    expect(document.querySelector('[data-slot="collapsible-trigger"]')).toBe(learning)
  })

  it("switches a Rule off from its closed row and saves it", async () => {
    const state = server([rule("r1", "New ASN Owner")])
    renderTab()
    await userEvent.click(await screen.findByRole("switch", { name: "New ASN Owner is on" }))
    await screen.findByText("New ASN Owner is off.")
    expect(state.puts).toEqual([{ url: "/api/notifications/rules/r1", body: { enabled: false } }])
    expect(await isOpen("New ASN Owner")).toBe(false)
    expect(within(await row("New ASN Owner")).getByText("Off")).toBeTruthy()
  })

  it.each([
    ["it tells nobody", { recipients: [] }, "Tells nobody"],
    ["every Channel it tells is off", { recipients: ["muted"] }, "Tells nobody"],
    ["its last send failed", { lastSendFailed: true, lastFired: new Date().toISOString() }, "Last send failed"],
    ["it has a warning", { problem: "No WAN Interface is set." }, "Can't measure"],
  ] as const)("opens a Rule by itself when %s", async (_why, more, word) => {
    server([
      rule("r1", "Quiet"),
      rule("r2", "Line busy", {
        ...more,
        recipients: [...((more as Partial<NotificationRule>).recipients ?? ["alpha"])],
      }),
    ])
    renderTab()
    expect(await isOpen("Line busy")).toBe(true)
    expect(await isOpen("Quiet")).toBe(false)
    expect(within(await row("Line busy")).getByText(word)).toBeTruthy()
  })

  it("leaves a Rule that is off closed, even when it would tell nobody", async () => {
    server([rule("r1", "Line busy", { enabled: false, recipients: [] })])
    renderTab()
    expect(await isOpen("Line busy")).toBe(false)
  })

  it("stays open while its problem is fixed in it", async () => {
    server([rule("r1", "Line busy", { recipients: [] })])
    renderTab()
    await userEvent.click(await screen.findByRole("button", { name: "alpha" }))
    await screen.findByText("Who Line busy tells is saved.")
    expect(await isOpen("Line busy")).toBe(true)
  })

  it("shows a viewer the rows with no switch, Add Rule or buttons", async () => {
    server([rule("r1", "Line busy", { builtin: false, recipients: [] })], ["read"])
    renderTab()
    expect(await isOpen("Line busy")).toBe(true)
    expect(screen.queryByRole("switch")).toBeNull()
    expect(screen.queryByRole("button", { name: /^Add Rule/ })).toBeNull()
    expect(screen.queryByRole("button", { name: /^Delete/ })).toBeNull()
    expect(screen.queryByRole("button", { name: /Message/ })).toBeNull()
    expect(screen.getByRole("button", { name: "alpha" }).matches(":disabled")).toBe(true)
  })

  it("opens a Rule just added, brings it into view and moves focus to it", async () => {
    server([rule("r1", "New ASN Owner"), rule("r2", "Line busy")])
    renderTab()
    await userEvent.click(await screen.findByRole("button", { name: "Add Rule" }))
    const sheet = await screen.findByRole("dialog")
    await userEvent.click(within(sheet).getByRole("button", { name: "Add Rule" }))
    const added = await row("Device seen")
    await waitFor(() => expect(added.getAttribute("aria-expanded")).toBe("true"))
    await waitFor(() => expect(scrolled).toHaveBeenCalledWith(added.closest('[data-slot="collapsible"]')))
    await waitFor(() => expect(document.activeElement).toBe(added))
    expect(await isOpen("Line busy")).toBe(false)
    // The marked row says it was added; a toast would cover it on a phone.
    expect(screen.queryByText("Rule added.")).toBeNull()
  })
})
