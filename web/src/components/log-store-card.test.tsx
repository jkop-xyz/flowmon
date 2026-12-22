// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it } from "vitest"

import { LogStoreRow } from "@/components/log-store-card"
import { expectNoInternalIds } from "@/test/no-internal-ids"

const syslog = { id: "68ad50c30b7d1e7e", kind: "syslog", name: "Network devices", enabled: true, settings: {}, created: "", secretsSet: [], locked: false, health: { state: "ok", since: "" } }
const info = {
  engine: "duckdb",
  path: "logs.duckdb",
  usedBytes: 1000,
  fileBytes: 2000,
  maxBytes: 0,
  retentionDays: 7,
  days: 1,
  queue: { queued: 0, capacity: 100 },
  oldestDay: "2026-12-01T00:00:00Z",
  sources: [
    { source: "68ad50c30b7d1e7e", accepted: 5, refused: 0, failed: 0 },
    { source: "00ff00ff00ff00ff", accepted: 2, refused: 0, failed: 0 },
  ],
}

afterEach(cleanup)

describe("LogStoreRow", () => {
  it("names each Data Source and never shows its ID", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    client.setQueryData(["log-store"], info)
    client.setQueryData(["sources"], { kinds: [{ name: "syslog", title: "Syslog", category: "logs", description: "", fields: [] }], sources: [syslog] })
    const { container } = render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <LogStoreRow />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    await userEvent.click(screen.getByRole("button", { name: "Log Store" }))
    expect(screen.getByText("Network devices")).toBeTruthy()
    expect(screen.getByText("deleted source")).toBeTruthy()
    expectNoInternalIds(container, [syslog.id, "00ff00ff00ff00ff"])
  })

  it("says that lines wait while the Log Store takes none", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    client.setQueryData(["log-store"], { ...info, engine: "clickhouse", queue: { queued: 40, capacity: 100, retrying: "connection refused" } })
    client.setQueryData(["sources"], { kinds: [], sources: [] })
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <LogStoreRow />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(screen.getByText("Can't be written")).toBeTruthy()
    expect(screen.getByText("The Log Store can't be written")).toBeTruthy()
    expect(screen.getByText(/40 lines wait in memory/)).toBeTruthy()
    expect(screen.getByText("connection refused")).toBeTruthy()
  })
})
