// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter, Route, Routes } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { SystemLogSettings } from "@/components/system-log-level"
import { TooltipProvider } from "@/components/ui/tooltip"
import { RequireAccess } from "@/components/require-access"
import { DiagnosticsSettings } from "@/pages/settings-page"
import type { Permission } from "@/lib/auth"
import type { SystemLogLevel, SystemLogLevelQuery } from "@/lib/system-logs"

const level = (over: Partial<SystemLogLevel> = {}): SystemLogLevel => ({
  level: "info",
  base: "info",
  now: "2026-12-08T10:00:00Z",
  ring: { size: 20000, len: 1200 },
  retentionDays: 7,
  logsRetentionDays: 30,
  effectiveRetentionDays: 7,
  dropped: 0,
  ...over,
})

function renderRows(data: SystemLogLevel) {
  const query = { isPending: false, isError: false, data } as unknown as SystemLogLevelQuery
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <TooltipProvider>
          <SystemLogSettings query={query} />
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const row = (name: string) => screen.getByRole("button", { name })

beforeEach(() => {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("Diagnostics rows", () => {
  it("shows the level Flowmon started with, closed", () => {
    renderRows(level())
    expect(row("Log level").textContent).toContain("Info")
    expect(row("Log level").getAttribute("aria-expanded")).toBe("false")
  })

  it("opens by itself while a temporary level is on, and says how long it has left", () => {
    renderRows(level({ level: "debug", revertAt: "2026-12-08T10:14:10Z" }))
    expect(row("Log level").textContent).toContain("Debug")
    expect(row("Log level").textContent).toContain("back to Info in 15 minutes")
    expect(row("Log level").getAttribute("aria-expanded")).toBe("true")
  })

  it("says when a level lasts until Flowmon restarts", () => {
    renderRows(level({ level: "debug" }))
    expect(row("Log level").textContent).toContain("until Flowmon restarts, then Info")
    expect(row("Log level").getAttribute("aria-expanded")).toBe("true")
  })

  it("shows the days of Flowmon's logs in effect, which the Logs retention may cap", () => {
    renderRows(level({ retentionDays: 14, effectiveRetentionDays: 3 }))
    expect(row("Keep Flowmon's logs").textContent).toContain("3 days")
    expect(row("Keep Flowmon's logs").getAttribute("aria-expanded")).toBe("false")
  })

  it("says 1 day for one day", () => {
    renderRows(level({ effectiveRetentionDays: 1 }))
    expect(row("Keep Flowmon's logs").textContent).toContain("1 day")
    expect(row("Keep Flowmon's logs").textContent).not.toContain("1 days")
  })
})

describe("the Diagnostics address", () => {
  const at = (permissions: Permission[]) => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
    client.setQueryData(["session"], { username: "test", permissions })
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/settings/diagnostics"]}>
          <Routes>
            <Route element={<RequireAccess />}>
              <Route path="/settings/diagnostics" element={<DiagnosticsSettings />} />
            </Route>
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    )
  }

  it("tells anyone without system:logs they have no access, not that the page is missing", () => {
    at(["read", "logs:read", "settings:write"])
    expect(screen.getByRole("heading", { name: "You don't have access to Diagnostics" })).toBeTruthy()
    expect(screen.queryByText(/Page not found/)).toBeNull()
  })
})
