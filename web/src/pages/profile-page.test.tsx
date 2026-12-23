// @vitest-environment jsdom
import { QueryClientProvider, focusManager } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { Toaster } from "@/components/toaster"
import { createQueryClient } from "@/lib/query-client"
import { toast } from "@/lib/toast"
import { ProfilePage } from "./profile-page"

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
  Element.prototype.scrollIntoView = () => {}
})
afterEach(() => {
  cleanup()
  toast.clear()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })
const at = "2026-12-01T10:00:00Z"
const session = (id: string, current = false) => ({
  id,
  browser: `Firefox ${id}`,
  clientIp: "192.0.2.4",
  createdAt: at,
  lastSeenAt: at,
  current,
})
const personal = {
  id: "c1",
  kind: "ntfy",
  kindName: "ntfy",
  name: "phone",
  enabled: true,
  settings: {},
  secretsSet: [],
  created: at,
  updated: at,
}

type World = {
  email?: string
  /** The user's own Channels and email choice, and why nothing reaches them. */
  reach?: { channels?: (typeof personal)[]; useEmail?: boolean; problem?: string }
  /** A Rule names the user. */
  named?: boolean
  twoFactor?: boolean
  mustChangePassword?: boolean
  mustSetUpTwoFactor?: boolean
  /** Signs in only through single sign-on. */
  noPassword?: boolean
  /** Single sign-on is on, and the account isn't linked to it. */
  sso?: boolean
  admin?: boolean
}

function server(w: World = {}) {
  const calls: string[] = []
  fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? "GET"
    calls.push(`${method} ${url}`)
    if (method === "DELETE" && url === "/api/me/sessions") return json({ ok: true })
    const user = { username: "maria", role: "operator", permissions: ["read", "rules:write", ...(w.admin ? ["users:admin"] : [])] }
    switch (url) {
      case "/api/auth/session":
        return json({
          user: { ...user, mustChangePassword: !!w.mustChangePassword, mustSetUpTwoFactor: !!w.mustSetUpTwoFactor },
        })
      case "/api/me":
        return json({ profile: { ...user, email: w.email ?? "", lastLoginAt: at, createdAt: at } })
      case "/api/me/notifications":
        return json({
          id: "u1",
          username: "maria",
          email: { address: w.email ?? "", use: !!w.reach?.useEmail, available: true },
          mutedRules: [],
          channels: w.reach?.channels ?? [],
          kinds: [],
          problem: w.reach?.problem,
        })
      case "/api/notifications/rules":
        return json(
          w.named
            ? [
                {
                  id: "r1",
                  name: "New Device",
                  sentence: "s",
                  enabled: true,
                  recipients: ["user:u1"],
                  kinds: [],
                  params: [],
                },
              ]
            : [],
        )
      case "/api/me/2fa":
        return json({ enabled: !!w.twoFactor, recoveryCodesLeft: 10, required: false, available: true, password: !w.noPassword })
      case "/api/me/sso":
        return json({ enabled: !!w.sso, linked: false, hasPassword: true })
      case "/api/me/sso/link":
        return json({ error: "the identity provider doesn't answer" }, 502)
      case "/api/me/tokens":
        return json({
          tokens: [
            {
              id: "t1",
              name: "grafana",
              prefix: "fm_ab",
              permissions: ["read"],
              createdAt: at,
              expiresAt: null,
              lastUsedAt: null,
              lastUsedIp: "",
            },
          ],
        })
      case "/api/me/sessions":
        return json({ sessions: [session("1", true), session("2"), session("3")] })
    }
    return json([])
  })
  return calls
}

function renderPage() {
  return render(
    <QueryClientProvider client={createQueryClient()}>
      <MemoryRouter initialEntries={["/profile"]}>
        <ConfirmProvider>
          <ProfilePage />
          <Toaster />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const row = (name: string) => screen.findByRole("button", { name })
const isOpen = async (name: string) => (await row(name)).getAttribute("aria-expanded") === "true"
const summary = async (name: string, text: string) =>
  expect(await within(await row(name)).findByText(text)).toBeTruthy()

describe("the Profile", () => {
  it("is one closed row per part, each with its current value", async () => {
    server({ email: "maria@example.org", reach: { useEmail: true, channels: [personal] } })
    renderPage()
    await summary("Account", "maria@example.org")
    await summary("Notifications", "Email and 1 Channel")
    await summary("Two-factor sign-in", "Off")
    await summary("API tokens", "1 token")
    await summary("Sessions", "3 sessions")
    for (const name of ["Account", "Notifications", "Password", "Two-factor sign-in", "API tokens", "Sessions"]) {
      expect(await isOpen(name)).toBe(false)
    }
  })

  it("says why linking an SSO account failed, on its row and in a toast", async () => {
    server({ sso: true })
    renderPage()
    expect(await isOpen("Single sign-on")).toBe(false)
    await userEvent.click(screen.getByRole("button", { name: "Link your SSO account" }))
    expect(await screen.findByText("Couldn't link your SSO account: the identity provider doesn't answer")).toBeTruthy()
    expect(screen.getByText("the identity provider doesn't answer")).toBeTruthy()
    expect(await isOpen("Single sign-on")).toBe(true)
  })

  it("lets an admin who has no password set a first one", async () => {
    const calls = server({ noPassword: true, admin: true })
    renderPage()
    await summary("Password", "None")
    await userEvent.click(await row("Password"))
    expect(screen.queryByLabelText("Current password")).toBeNull()
    await userEvent.type(screen.getByLabelText("New password"), "my first password")
    await userEvent.type(screen.getByLabelText("Repeat the new password"), "my first password")
    await userEvent.click(screen.getByRole("button", { name: "Set password" }))
    await waitFor(() => expect(calls).toContain("POST /api/me/password"))
  })

  it("sends anyone else who has no password to an admin", async () => {
    server({ noPassword: true })
    renderPage()
    await summary("Password", "None")
    await userEvent.click(await row("Password"))
    expect(screen.getByText(/An admin can give it one/)).toBeTruthy()
    expect(screen.queryByLabelText("New password")).toBeNull()
  })

  it("says when there is no email address, and two-factor sign-in is on", async () => {
    server({ twoFactor: true })
    renderPage()
    await summary("Account", "No email address")
    await summary("Two-factor sign-in", "On")
  })

  it("ends the other sessions from the closed row", async () => {
    const calls = server()
    renderPage()
    await userEvent.click(await screen.findByRole("button", { name: "End all other sessions" }))
    await userEvent.click(await screen.findByRole("button", { name: "End other sessions" }))
    await waitFor(() => expect(calls).toContain("DELETE /api/me/sessions"))
    expect(await isOpen("Sessions")).toBe(false)
  })

  it("opens API tokens at the new token's form from Add token", async () => {
    server()
    renderPage()
    await userEvent.click(await screen.findByRole("button", { name: "Add token" }))
    expect(await isOpen("API tokens")).toBe(true)
    expect(screen.getByRole("heading", { name: "Add token" })).toBeTruthy()
  })

  it("opens Two-factor sign-in at its setup from Set up", async () => {
    server()
    renderPage()
    await userEvent.click(await screen.findByRole("link", { name: "Set up" }))
    expect(await isOpen("Two-factor sign-in")).toBe(true)
    expect(screen.getByRole("button", { name: "Start setup" })).toBeTruthy()
  })

  it("opens Notifications by itself when a Rule names you and nothing reaches you", async () => {
    server({ named: true, reach: { problem: "no Channel and no email" } })
    renderPage()
    await waitFor(async () => expect(await isOpen("Notifications")).toBe(true))
    await summary("Notifications", "Nothing reaches you")
  })

  it("leaves Notifications closed when nothing reaches you but nothing names you either", async () => {
    server({ reach: { problem: "no Channel and no email" } })
    renderPage()
    await summary("Notifications", "Nothing reaches you")
    expect(await isOpen("Notifications")).toBe(false)
  })

  it("opens Password for a user who must change it", async () => {
    server({ mustChangePassword: true })
    renderPage()
    await waitFor(async () => expect(await isOpen("Password")).toBe(true))
  })

  it("opens Two-factor sign-in for a user who must set it up", async () => {
    server({ mustSetUpTwoFactor: true })
    renderPage()
    await waitFor(async () => expect(await isOpen("Two-factor sign-in")).toBe(true))
  })

  it("gives each row a heading, so the page's outline lists its parts", async () => {
    server()
    renderPage()
    await row("Sessions")
    for (const name of ["Account", "Notifications", "Password", "Two-factor sign-in", "API tokens", "Sessions"]) {
      expect(await screen.findByRole("heading", { level: 2, name })).toBeTruthy()
    }
  })

  it("keeps the recovery codes on screen when the two-factor status refetches before Done", async () => {
    let enabled = false
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      const m = init?.method ?? "GET"
      const user = { username: "maria", role: "operator", permissions: ["read"] }
      if (url === "/api/auth/session") return json({ user })
      if (url === "/api/me")
        return json({ profile: { ...user, email: "", lastLoginAt: at, createdAt: at } })
      if (url === "/api/me/2fa") return json({ enabled, recoveryCodesLeft: 10, required: false, available: true, password: true })
      if (url === "/api/me/2fa/setup" && m === "POST")
        return json({ secret: "JBSWY3DPEHPK3PXP", uri: "otpauth://totp/x?secret=JBSWY3DPEHPK3PXP" })
      if (url === "/api/me/2fa/enable" && m === "POST") {
        enabled = true
        return json({ recoveryCodes: ["aaaa-bbbb", "cccc-dddd"] })
      }
      if (url === "/api/me/sso") return json({ enabled: false })
      if (url === "/api/me/tokens") return json({ tokens: [] })
      if (url === "/api/me/sessions") return json({ sessions: [] })
      if (url === "/api/me/notifications")
        return json({ id: "u1", username: "maria", email: { address: "", use: false, available: true }, mutedRules: [], channels: [], kinds: [] })
      return json([])
    })
    renderPage()
    await userEvent.click(await screen.findByRole("link", { name: "Set up" }))
    await userEvent.click(await screen.findByRole("button", { name: "Start setup" }))
    await userEvent.type(await screen.findByLabelText("Code from the app"), "123456")
    await userEvent.click(screen.getByRole("button", { name: "Turn on" }))
    expect(await screen.findByText("aaaa-bbbb")).toBeTruthy()
    // The person leaves to save the codes in a password manager and comes back a minute later.
    vi.useFakeTimers({ toFake: ["Date"] })
    vi.setSystemTime(Date.now() + 60_000)
    act(() => {
      focusManager.setFocused(false)
      focusManager.setFocused(true)
    })
    await waitFor(() => expect(fetchMock.mock.calls.filter(([u]) => u === "/api/me/2fa").length).toBeGreaterThan(1))
    await new Promise((r) => setTimeout(r, 50))
    expect(screen.queryByText("aaaa-bbbb")).toBeTruthy()
  })
})
