// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { LogStoreRow } from "@/components/log-store-card"
import { lineCount } from "@/lib/logs"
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

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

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

  describe("the table by Data Source", () => {
    const gone = "00ff00ff00ff00ff"
    const settings = {
      retention: { logs: { seconds: 30 * 86400, locked: false, env: "FLOWMON_RETENTION_LOGS" } },
      logSourceRetentionDays: { [syslog.id]: 90 },
      minRetentionDays: 1,
      maxRetentionDays: 730,
    }
    const everyone = ["read", "logs:read", "sources:write", "settings:write"]
    let sizes: { source: string; lines: number; bytes: number }[]
    const fetchMock = vi.fn()
    const calls = (method: string) => fetchMock.mock.calls.filter(([, i]) => i?.method === method)

    beforeEach(() => {
      vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
      sizes = [
        { source: syslog.id, lines: 5, bytes: 3 * 1024 },
        { source: gone, lines: 2, bytes: 1024 },
      ]
      vi.stubGlobal(
        "fetch",
        fetchMock.mockReset().mockImplementation(async (url: string, init?: RequestInit) => {
          if (init?.method === "DELETE") {
            sizes = sizes.filter((s) => s.source !== gone)
            return Response.json({ done: true, lines: 2 })
          }
          if (init?.method === "PUT") return Response.json({ ...settings, ...JSON.parse(String(init.body)) })
          if (url.includes("/sizes")) return Response.json({ complete: true, sources: sizes })
          return Response.json(url.includes("log-store") ? { ...info, sources: [info.sources[0]] } : { count: 2, cutShort: [] })
        }),
      )
    })

    const show = async (permissions: string[]) => {
      const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
      client.setQueryData(["session"], { username: "ann", permissions })
      client.setQueryData(["settings"], settings)
      client.setQueryData(["log-store"], { ...info, sources: [info.sources[0], { source: "flowmon", accepted: 9, refused: 0, failed: 0 }] })
      client.setQueryData(["sources"], { kinds: [{ name: "syslog", title: "Syslog", category: "logs", description: "", fields: [] }], sources: [syslog] })
      render(
        <QueryClientProvider client={client}>
          <MemoryRouter>
            <LogStoreRow />
          </MemoryRouter>
        </QueryClientProvider>,
      )
      await userEvent.click(screen.getByRole("button", { name: "Log Store" }))
      await screen.findByText("3.0 KiB")
    }
    const bins = () => screen.queryAllByRole("button", { name: /^Delete lines of/ }).map((b) => b.getAttribute("aria-label"))

    it("lists what each takes, also one that sent nothing since the start", async () => {
      await show(["read"])
      expect(screen.getByText("deleted source")).toBeTruthy()
      expect(screen.getByText("1.0 KiB").title).toBe(lineCount(2))
      expect(screen.getByText("90 days")).toBeTruthy()
      expect(screen.queryByRole("button", { name: /Change it for/ })).toBeNull()
    })

    it("has a bin for every one but Flowmon, for those who may change Data Sources", async () => {
      await show(everyone)
      expect(bins()).toEqual([expect.stringContaining("Network devices"), "Delete lines of deleted source"])
      cleanup()
      await show(["read", "logs:read"])
      expect(bins()).toEqual([])
      expect(screen.queryByRole("button", { name: "Delete old lines" })).toBeNull()
    })

    it("deletes every line of a deleted source, whose row goes with them", async () => {
      await show(everyone)
      await userEvent.click(screen.getByRole("button", { name: "Delete lines of deleted source" }))
      const dialog = within(screen.getByRole("dialog"))
      expect(dialog.queryByRole("radio", { name: "Lines that match this page's filters" })).toBeNull() // there is no search here
      expect(await dialog.findByText(lineCount(2))).toBeTruthy()
      await userEvent.click(dialog.getByRole("button", { name: "Delete lines" }))
      await vi.waitFor(() => expect(screen.queryByText("deleted source")).toBeNull())
      expect(calls("DELETE").map(([url]) => url)).toEqual([`/api/logs?source=${gone}`])
    })

    it("starts Delete old lines with every Data Source and an age", async () => {
      await show(everyone)
      await userEvent.click(screen.getByRole("button", { name: "Delete old lines" }))
      const dialog = within(screen.getByRole("dialog"))
      expect(await dialog.findByText(lineCount(2))).toBeTruthy()
      await userEvent.click(dialog.getByRole("button", { name: "Delete lines" }))
      await vi.waitFor(() => expect(calls("DELETE")).toHaveLength(1))
      const q = new URL(String(calls("DELETE")[0][0]), "http://x").searchParams
      expect(q.getAll("source")).toEqual([syslog.id, gone])
      expect(q.get("to")).toBeTruthy()
    })

    it("sets how long one source's lines are kept, and makes it like the rest again", async () => {
      await show(everyone)
      await userEvent.click(screen.getByRole("button", { name: /^Kept for 30 days. Change it for deleted source/ }))
      await userEvent.click(screen.getByRole("radio", { name: "Its own time" }))
      const field = screen.getByRole("spinbutton", { name: "Days" })
      await userEvent.clear(field)
      await userEvent.type(field, "3")
      expect(screen.getByText(/Older lines are deleted/)).toBeTruthy()
      await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Save" }))
      await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
      await userEvent.click(screen.getByRole("button", { name: /^Kept for 3 days/ }))
      await userEvent.click(screen.getByRole("radio", { name: "As long as other logs" }))
      await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Save" }))
      await vi.waitFor(() => expect(calls("PUT")).toHaveLength(2))
      expect(calls("PUT").map(([, i]) => JSON.parse(String(i.body)))).toEqual([{ logSourceRetentionDays: { [gone]: 3 } }, { logSourceRetentionDays: { [gone]: null } }])
    })

    it("sets how long logs are kept", async () => {
      await show(everyone)
      const field = screen.getByRole("spinbutton", { name: "Keep logs for (days)" })
      await userEvent.clear(field)
      await userEvent.type(field, "14")
      await userEvent.click(screen.getByRole("button", { name: "Save" }))
      await vi.waitFor(() => expect(calls("PUT")).toHaveLength(1))
      expect(JSON.parse(String(calls("PUT")[0][1].body))).toEqual({ retentionDays: { logs: 14 } })
    })
  })
})
