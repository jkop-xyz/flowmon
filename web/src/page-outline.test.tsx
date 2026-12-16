// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter, Route, Routes } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import { RetentionCard } from "@/components/collection-settings"
import type { Permission } from "@/lib/auth"
import { DevicePage } from "@/pages/host-pages"
import { ProfilePage } from "@/pages/profile-page"
import { SettingsLayout } from "@/pages/settings-page"

const everything: Permission[] = [
  "read", "settings:write", "labels:write", "users:admin", "exporters:write", "sources:write", "logs:read", "system:logs",
]

beforeEach(() => {
  // Every request fails the same way: what is checked is the page's frame, which draws before any data.
  vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(JSON.stringify({ error: "not in this test" }), { status: 500 }))))
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
  Element.prototype.scrollIntoView = () => {}
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderAt(path: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  client.setQueryData(["session"], { username: "ann", permissions: everything })
  client.setQueryData(["profile"], {
    profile: { username: "ann", role: "admin", permissions: everything, email: "", lastLoginAt: null, createdAt: "2026-01-01T00:00:00Z" },
  })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <TooltipProvider>
          <ConfirmProvider>
            <Routes>
              <Route path="/devices/:mac" element={<DevicePage />} />
              <Route path="/profile" element={<ProfilePage />} />
              <Route path="/settings" element={<SettingsLayout />}>
                <Route path="retention" element={<RetentionCard />} />
              </Route>
            </Routes>
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const levels = () => screen.getAllByRole("heading").map((h) => Number(h.tagName.slice(1)))

describe.each([
  ["a Device", "/devices/aa:bb:cc:dd:ee:ff"],
  ["the Profile", "/profile"],
  ["a Settings page", "/settings/retention"],
])("the outline of %s", (_name, path) => {
  it("has one h1 and no skipped level", async () => {
    renderAt(path)
    await screen.findAllByRole("heading", { level: 1 })
    const all = levels()
    expect(all.filter((l) => l === 1)).toHaveLength(1)
    expect(all.length).toBeGreaterThan(2) // more than the title: the cards are drawn
    all.slice(1).forEach((level, i) => expect(level, `h${level} after h${all[i]}`).toBeLessThanOrEqual(all[i] + 1))
  })
})
