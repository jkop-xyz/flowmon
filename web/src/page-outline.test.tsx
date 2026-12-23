// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter, Route, Routes } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { Permission } from "@/lib/auth"
import { DevicePage } from "@/pages/device-page"
import { LocalHostPage } from "@/pages/host-pages"
import { ExporterPage } from "@/pages/exporter-page"
import { ProfilePage } from "@/pages/profile-page"
import { AuditSettings, DiagnosticsSettings, SettingsPage, UsersSettings } from "@/pages/settings-page"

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
  client.setQueryData(["exporters"], {
    now: new Date().toISOString(), listeners: [], started: "2026-01-01T00:00:00Z", droppedOverExporterLimit: 0, maxExporters: 64, droppedOverPendingLimit: 0, maxPending: 16,
    exporters: [{
      address: "198.51.100.1", approval: "approved", seen: true, name: "edge-router", role: "edge", classificationMode: "address",
      firstSeen: "2026-01-01T00:00:00Z", lastSeen: new Date().toISOString(), lastSource: "198.51.100.1", observationDomains: [],
      deviations: [], templates: [], templateCount: 0, findings: [], timing: null, sampling: null, subnets: [], samplingRate: 0,
      multiplePoints: false, pendingDroppedRecords: 0, ignoredDatagrams: 0, datagrams: 1, bytes: 1, messages: 1, records: 1, counting: null,
    }],
  })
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
              <Route path="/hosts/*" element={<LocalHostPage />} />
              <Route path="/sources/exporters/:address" element={<ExporterPage />} />
              <Route path="/profile" element={<ProfilePage />} />
              <Route path="/settings" element={<SettingsPage />} />
              <Route path="/settings/users" element={<UsersSettings />} />
              <Route path="/settings/audit" element={<AuditSettings />} />
              <Route path="/settings/diagnostics" element={<DiagnosticsSettings />} />
            </Routes>
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const levels = () => screen.getAllByRole("heading").map((h) => Number(h.tagName.slice(1)))

const pages = [
  ["a Device", "/devices/aa:bb:cc:dd:ee:ff"],
  ["a Local Host", "/hosts/192.0.2.7"],
  ["an Exporter", "/sources/exporters/198.51.100.1"],
  ["the Profile", "/profile"],
  ["the Settings page", "/settings"],
]
/** Pages of one part: a title and the part, with few headings. */
const parts = [
  ["Users", "/settings/users"],
  ["the Audit log", "/settings/audit"],
  ["Diagnostics", "/settings/diagnostics"],
]

describe.each(pages)("the outline of %s", (_name, path) => {
  it("has one h1 and no skipped level", async () => {
    renderAt(path)
    await screen.findAllByRole("heading", { level: 1 })
    const all = levels()
    expect(all.filter((l) => l === 1)).toHaveLength(1)
    expect(all.length).toBeGreaterThan(2) // more than the title: the cards are drawn
    all.slice(1).forEach((level, i) => expect(level, `h${level} after h${all[i]}`).toBeLessThanOrEqual(all[i] + 1))
  })
})

describe.each([...pages, ...parts])("the title of %s", (_name, path) => {
  it("says its title once: no heading under the h1 repeats it", async () => {
    renderAt(path)
    const [title] = await screen.findAllByRole("heading", { level: 1 })
    const name = title.textContent?.trim()
    expect(screen.getAllByRole("heading").filter((h) => h !== title && h.textContent?.trim() === name).map((h) => h.outerHTML)).toEqual([])
  })
})
