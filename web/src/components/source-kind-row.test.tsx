// @vitest-environment jsdom
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import type { DataSourceWire as DataSource, SourceInput, SourceKind } from "@/lib/api"
import { sourcesQuery } from "@/lib/queries"
import { createQueryClient } from "@/lib/query-client"
import { SourcesPage } from "@/pages/sources-page"

const kinds: SourceKind[] = [
  {
    name: "adguard",
    title: "AdGuard Home",
    category: "enrichment",
    description: "DNS.",
    fields: [
      { key: "url", label: "URL", type: "url", endpoint: true, required: true },
      { key: "interval", label: "Interval", type: "text" },
      { key: "password", label: "Password", type: "secret" },
    ],
  },
]
const source = (id: string, name: string, more: Partial<DataSource> = {}): DataSource => ({
  id,
  kind: "adguard",
  name,
  enabled: true,
  settings: { url: "http://192.0.2.1", interval: "15" },
  created: "2026-12-01T00:00:00Z",
  secretsSet: ["password"],
  locked: false,
  health: { state: "ok", since: "2026-12-01T00:00:00Z" },
  ...more,
})

let client: QueryClient
let sources: DataSource[]
let puts: { id: string; body: SourceInput }[]
/** What GET /api/sources waits for before it answers. */
let onGet: () => Promise<unknown>

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

beforeEach(() => {
  puts = []
  onGet = async () => {}
  Element.prototype.scrollIntoView = vi.fn()
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "PUT") {
        const body = JSON.parse(String(init.body)) as SourceInput
        const id = String(url).split("/").pop()!
        puts.push({ id, body })
        const { password, ...settings } = body.settings
        const saved = { ...sources.find((s) => s.id === id)!, ...body, settings }
        sources = sources.map((s) => (s.id === id ? saved : s))
        return json({ ...saved, generated: password ? { password } : undefined })
      }
      if (url === "/api/sources") {
        try {
          await onGet()
        } catch (e) {
          return json({ error: (e as Error).message }, 500)
        }
        return json({ kinds, sources })
      }
      throw new Error("offline")
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

async function show(...given: DataSource[]) {
  sources = given
  client = createQueryClient()
  client.setQueryData(["session"], { username: "test", permissions: ["read", "sources:write"] })
  client.setQueryData(["exporters"], { listeners: [], exporters: [] })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[`/sources?adguard=${given[0].id}`]}>
        <ConfirmProvider>
          <SourcesPage />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  await screen.findByDisplayValue(given[0].name)
}
const input = (id: string, key: string) => document.getElementById(`source-${id}-${key}`) as HTMLInputElement
const replace = async (el: HTMLInputElement, text: string) => {
  await userEvent.clear(el)
  await userEvent.type(el, text)
}
const save = (id: string) => userEvent.click(within(input(id, "name").closest("form")!).getByRole("button", { name: "Save" }))
const poll = (change?: (s: DataSource[]) => DataSource[]) =>
  act(async () => {
    if (change) sources = change(sources)
    await client.refetchQueries({ queryKey: sourcesQuery().queryKey })
    await new Promise((r) => setTimeout(r, 5))
  })

describe("a Data Source's form", () => {
  it("shows what was saved at once, and the next save keeps it", async () => {
    await show(source("a", "Alpha"))
    // The refresh after a save is slow, so the form has only the save's own answer to go by.
    onGet = () => new Promise(() => {})
    await replace(input("a", "url"), "http://192.0.2.99")
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(1))
    await waitFor(() => expect(input("a", "url").value).toBe("http://192.0.2.99"))
    await replace(input("a", "name"), "Alpha 2")
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(2))
    expect(puts[1].body).toMatchObject({ name: "Alpha 2", settings: { url: "http://192.0.2.99" } })
  })

  it("never keeps a secret an answer carried in the cache", async () => {
    await show(source("a", "Alpha"))
    onGet = () => new Promise(() => {})
    await userEvent.type(input("a", "password"), "hunter2")
    await save("a")
    await waitFor(() => expect(input("a", "password").value).toBe(""))
    expect(JSON.stringify(client.getQueryData(sourcesQuery().queryKey))).not.toContain("hunter2")
  })

  it("is off after Turn off, and the next save leaves it off", async () => {
    const failing: DataSource["health"] = {
      state: "failing",
      since: "2026-12-01T00:00:00Z",
      lastError: "2026-12-01T00:00:00Z",
      diagnosis: { code: "port_in_use", params: { port: "5514" }, raw: "bind: address already in use" },
    } as DataSource["health"]
    await show(source("a", "Alpha", { health: failing }))
    onGet = () => new Promise(() => {})
    await replace(input("a", "interval"), "60")
    await userEvent.click(screen.getByRole("button", { name: "Turn off" }))
    await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Turn off" }))
    await waitFor(() => expect(puts).toHaveLength(1))
    await waitFor(() => expect(input("a", "enabled").getAttribute("aria-checked")).toBe("false"))
    // What was being typed is still there.
    expect(input("a", "interval").value).toBe("60")
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(2))
    expect(puts[1].body).toMatchObject({ enabled: false, settings: { interval: "60" } })
  })

  it("keeps edits through a poll, and shows what the poll changed elsewhere", async () => {
    await show(source("a", "Alpha"))
    await replace(input("a", "name"), "Alpha 2")
    await poll((all) => all.map((s) => ({ ...s, name: "Renamed", settings: { ...s.settings, url: "http://192.0.2.50" } })))
    expect(input("a", "name").value).toBe("Alpha 2")
    expect(input("a", "url").value).toBe("http://192.0.2.50")
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0].body).toMatchObject({ name: "Alpha 2", settings: { url: "http://192.0.2.50", interval: "15" } })
  })

  it("keeps edits through a poll that fails", async () => {
    await show(source("a", "Alpha"))
    await replace(input("a", "name"), "Alpha 2")
    onGet = () => Promise.reject(new Error("the store is busy"))
    await poll()
    expect(await screen.findByText("the store is busy", undefined, { timeout: 3000 })).toBeTruthy()
    expect(input("a", "name").value).toBe("Alpha 2")
  })

  it("keeps edits when another source of its kind is saved or cancelled", async () => {
    await show(source("a", "Alpha"), source("b", "Beta"))
    await userEvent.click(screen.getByRole("button", { name: /^Beta/ }))
    await replace(input("b", "name"), "Beta 2")
    await replace(input("a", "name"), "Alpha 2")
    await userEvent.click(within(input("a", "name").closest("form")!).getByRole("button", { name: "Cancel" }))
    expect(input("a", "name").value).toBe("Alpha")
    expect(input("b", "name").value).toBe("Beta 2")
    await replace(input("a", "name"), "Alpha 3")
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(input("b", "name").value).toBe("Beta 2")
  })
})
