// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { createQueryClient } from "@/lib/query-client"
import { NotificationsPage } from "./notifications-page"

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
  vi.unstubAllGlobals()
})

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200 })
const channel = {
  id: "ops",
  kind: "ntfy",
  kindName: "ntfy",
  name: "ops",
  enabled: true,
  settings: { url: "https://ntfy.example.net/ops" },
  secretsSet: [],
  created: "",
  updated: "",
}
const report = {
  id: "w",
  name: "Weekly",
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
}

function serve(permissions: string[]) {
  fetchMock.mockImplementation(async (url: string) => {
    if (url === "/api/auth/session") return json({ user: { username: "me", role: "viewer", permissions } })
    if (url === "/api/notifications/channels") return json([channel])
    if (url === "/api/notifications/reports") return json([report])
    if (url.startsWith("/api/notifications/events")) return json({ events: [], total: 0 })
    if (url === "/api/settings") return json({ publicUrl: { value: "https://flowmon.example.net" } })
    if (url === "/api/notifications/user-email") return json({ channel: "" })
    return json([])
  })
}

function open(path: string) {
  render(
    <QueryClientProvider client={createQueryClient()}>
      <MemoryRouter initialEntries={[path]}>
        <ConfirmProvider>
          <Routes>
            <Route path="/notifications/:tab" element={<NotificationsPage />} />
          </Routes>
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe("rows on the Channels and Reports tabs", () => {
  it.each([
    { who: "an operator", permissions: ["read", "rules:write"], path: "/notifications/channels", name: "ops" },
    { who: "a viewer", permissions: ["read"], path: "/notifications/channels", name: "ops" },
    { who: "a viewer", permissions: ["read"], path: "/notifications/reports", name: "Weekly" },
  ])("open for $who at $path", async ({ permissions, path, name }) => {
    serve(permissions)
    open(path)
    const row = await screen.findByRole("button", { name })
    await userEvent.click(row)
    expect(row.getAttribute("aria-expanded")).toBe("true")
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull()
    expect(screen.queryByRole("switch")).toBeNull()
    expect(screen.queryByRole("button", { name: /^Add/ })).toBeNull()
  })

  it("shows an operator who may change Channels the controls", async () => {
    serve(["read", "channels:write"])
    open("/notifications/channels")
    await userEvent.click(await screen.findByRole("button", { name: "ops" }))
    expect(screen.getByRole("button", { name: "Edit" })).toBeTruthy()
    expect(screen.getByRole("switch", { name: "ops is on" })).toBeTruthy()
  })
})
