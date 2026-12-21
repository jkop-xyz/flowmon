// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { Permission } from "@/lib/auth"
import { StoresSettings } from "@/pages/settings-page"

const admin: Permission[] = ["read", "settings:write", "backup"]
const viewer: Permission[] = ["read"]

const flowStore = {
  engine: "duckdb",
  path: "flows.duckdb",
  usedBytes: 21.5 * 1024 * 1024,
  fileBytes: 22 * 1024 * 1024,
  maxBytes: 0,
  memoryBytes: 0,
  memoryLimit: "1GB",
  threads: 2,
  rawDays: 1,
  oldestRawDay: "2026-12-01T00:00:00Z",
  backupToken: false,
}
const logStore = {
  engine: "duckdb",
  path: "logs.duckdb",
  usedBytes: 1000,
  fileBytes: 2000,
  maxBytes: 0,
  retentionDays: 7,
  days: 1,
  queue: { queued: 0, capacity: 100 },
  oldestDay: "2026-12-01T00:00:00Z",
  sources: [] as { source: string; accepted: number; refused: number; failed: number }[],
}
const status = {
  appStore: { configured: true, available: true, driver: "sqlite" },
  flowStore: { engine: "duckdb" },
  logStore: { engine: "duckdb" },
}
const idle = {
  store: "flows",
  label: "Flow Store",
  phase: "idle",
  active: "duckdb",
  daysTotal: 0,
  daysCopied: 0,
  recordsTotal: 0,
  recordsCopied: 0,
}
const storage = { engines: [], connections: [], stores: [idle] }

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(() => new Promise(() => {})),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderStores(data: Record<string, unknown> = {}, permissions = admin) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  client.setQueryData(["session"], { username: "ann", permissions })
  const all = {
    status,
    "flow-store": flowStore,
    "log-store": logStore,
    storage,
    settings: undefined,
    sources: { kinds: [], sources: [] },
    ...data,
  }
  for (const [key, value] of Object.entries(all)) if (value !== undefined) client.setQueryData([key], value)
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <TooltipProvider>
          <ConfirmProvider>
            <StoresSettings />
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const row = (name: string) => screen.getByRole("button", { name })
const expanded = (name: string) => row(name).getAttribute("aria-expanded")

describe("the Stores rows", () => {
  it("are closed with each store's engine, state, size and days on its summary", () => {
    renderStores()
    for (const name of ["App Store", "Flow Store", "Backup", "Log Store", "Storage engines"])
      expect(expanded(name)).toBe("false")
    expect(row("App Store").getAttribute("aria-describedby")).toBeTruthy()
    expect(screen.getByText("SQLite (built in)")).toBeTruthy()
    expect(screen.getByText("Answering")).toBeTruthy()
    expect(screen.getByText("21.5 MiB")).toBeTruthy()
    expect(screen.getByText(/DuckDB · 1 day/)).toBeTruthy()
    expect(screen.getByText("Flow Store on DuckDB · Log Store on DuckDB")).toBeTruthy()
  })

  it("offer Download a backup on the closed Backup row, to those allowed", () => {
    renderStores()
    expect(screen.getByRole("link", { name: "Download a backup" }).getAttribute("href")).toContain("backup")
    expect(expanded("Backup")).toBe("false")
  })

  it("show a Viewer the summaries without the backup or the engines", () => {
    renderStores({}, viewer)
    expect(screen.queryByRole("link", { name: "Download a backup" })).toBeNull()
    expect(screen.queryByRole("button", { name: "Storage engines" })).toBeNull()
    expect(expanded("Flow Store")).toBe("false")
  })

  it.each([
    [
      "App Store",
      "the App Store doesn't answer",
      { status: { ...status, appStore: { configured: true, available: false, driver: "postgres" } } },
    ],
    [
      "Flow Store",
      "the Flow Store is over its size cap",
      { "flow-store": { ...flowStore, maxBytes: 1, cap: { over: true, dropped: [] } } },
    ],
    ["Log Store", "the Log Store can't be read", { "log-store": { ...logStore, unavailable: "disk gone" } }],
    [
      "Log Store",
      "lines were refused",
      { "log-store": { ...logStore, sources: [{ source: "a", accepted: 1, refused: 3, failed: 0 }] } },
    ],
    [
      "Log Store",
      "lines failed",
      { "log-store": { ...logStore, sources: [{ source: "a", accepted: 1, refused: 0, failed: 2 }] } },
    ],
    [
      "Storage engines",
      "a move is running",
      {
        storage: {
          ...storage,
          stores: [
            { ...idle, phase: "moving", target: "c1", daysTotal: 4, daysCopied: 1, recordsTotal: 10, recordsCopied: 2 },
          ],
        },
      },
    ],
  ])("open %s by itself when %s", (name, _when, data) => {
    renderStores(data)
    expect(expanded(name)).toBe("true")
    for (const other of ["App Store", "Flow Store", "Log Store", "Storage engines"].filter((n) => n !== name))
      expect(expanded(other)).toBe("false")
  })
})
