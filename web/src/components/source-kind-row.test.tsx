// @vitest-environment jsdom
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { Link, MemoryRouter, Route, Routes } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import type { DataSourceWire as DataSource, SourceInput, SourceKind } from "@/lib/api"
import { sourcesQuery } from "@/lib/queries"
import { createQueryClient } from "@/lib/query-client"
import { toast } from "@/lib/toast"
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
const otlp: SourceKind = {
  name: "otlp",
  title: "OTLP logs",
  category: "logs",
  description: "Logs.",
  receivePath: "/otlp",
  fields: [{ key: "key", label: "Key", type: "secret", required: true, generated: true }],
}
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
let served: SourceKind[]
let puts: { id: string; body: SourceInput }[]
/** What GET /api/sources waits for before it answers. */
let onGet: () => Promise<unknown>
/** What a save waits for before the server stores it. */
let onSave: () => Promise<unknown>
/** Holds the saves from now on until the returned function is called. */
function holdSaves() {
  let release = () => {}
  const held = new Promise<void>((ok) => (release = ok))
  onSave = () => held
  return release
}

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

beforeEach(() => {
  puts = []
  served = kinds
  onGet = async () => {}
  onSave = async () => {}
  Element.prototype.scrollIntoView = vi.fn()
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "POST" && url === "/api/sources") {
        const body = JSON.parse(String(init.body)) as SourceInput
        await onSave()
        const { password: _, ...settings } = body.settings
        sources = [...sources, source("made", body.name, { ...body, settings })]
        return json(sources.at(-1))
      }
      if (init?.method === "PUT") {
        const body = JSON.parse(String(init.body)) as SourceInput
        const id = String(url).split("/").pop()!
        await onSave()
        puts.push({ id, body })
        const { password, ...settings } = body.settings
        const saved = { ...sources.find((s) => s.id === id)!, ...body, settings }
        sources = sources.map((s) => (s.id === id ? saved : s))
        return json({ ...saved, generated: password ? { password } : undefined })
      }
      if (init?.method === "POST" && url.endsWith("/rotate")) {
        const id = url.split("/").at(-2)
        sources = sources.map((s) => (s.id === id ? { ...s, secretsSet: ["key"], health: { state: "disabled", since: s.created } } : s))
        return json({ ...sources.find((s) => s.id === id)!, generated: { key: "flm_new" } })
      }
      if (url === "/api/sources") {
        try {
          await onGet()
        } catch (e) {
          return json({ error: (e as Error).message }, 500)
        }
        return json({ kinds: served, sources })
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
      <MemoryRouter initialEntries={[`/sources?${given[0].kind}=${given[0].id}`]}>
        <ConfirmProvider>
          <Link to="/flows">Flows</Link>
          <Routes>
            <Route path="/sources" element={<SourcesPage />} />
            <Route path="/flows" element={<p>Flows page</p>} />
          </Routes>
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
/** A save, and opening the add form, ends with the focus on the kind's row, which comes before its sources. Before that, it would move away from what is typed. */
const saved = () => waitFor(() => expect(document.activeElement).toBe(screen.getAllByRole("button", { name: /^AdGuard Home/ })[0]))
/** Long enough for an answer to be drawn, and for the focus to move if it is going to. */
const settle = () => act(() => new Promise((r) => setTimeout(r, 60)))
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
    await saved()
    expect(input("a", "url").value).toBe("http://192.0.2.99")
    await replace(input("a", "name"), "Alpha 2")
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(2))
    expect(puts[1].body).toMatchObject({ name: "Alpha 2", settings: { url: "http://192.0.2.99" } })
  })

  it("keeps what is typed while a save is under way, with the focus in it, for the next save", async () => {
    await show(source("a", "Alpha"))
    const release = holdSaves()
    await replace(input("a", "url"), "http://192.0.2.99")
    await replace(input("a", "name"), "Alpha 2")
    await save("a")
    await replace(input("a", "interval"), "60")
    // Back to how it was before the save is a change to what is being saved.
    await replace(input("a", "name"), "Alpha")
    release()
    await waitFor(() => expect(puts).toHaveLength(1))
    await settle()
    expect(puts[0].body).toMatchObject({ name: "Alpha 2", settings: { url: "http://192.0.2.99", interval: "15" } })
    expect([input("a", "name").value, input("a", "url").value, input("a", "interval").value]).toEqual(["Alpha", "http://192.0.2.99", "60"])
    expect(document.activeElement).toBe(input("a", "name"))
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(2))
    expect(puts[1].body).toMatchObject({ name: "Alpha", settings: { url: "http://192.0.2.99", interval: "60" } })
  })

  it("carries what is typed while a new source is being added into that source's form", async () => {
    await show(source("a", "Alpha"))
    await userEvent.click(screen.getByRole("button", { name: /^Add/ }))
    await waitFor(() => expect(input("new", "url")).toBeTruthy())
    await settle()
    const release = holdSaves()
    await replace(input("new", "name"), "Beta")
    await userEvent.type(input("new", "url"), "http://192.0.2.2")
    await userEvent.click(within(input("new", "name").closest("form")!).getByRole("button", { name: "Add" }))
    await replace(input("new", "interval"), "60")
    await userEvent.click(input("a", "name"))
    release()
    await waitFor(() => expect(input("made", "interval")).toBeTruthy())
    expect(input("new", "name")).toBeNull()
    expect([input("made", "name").value, input("made", "url").value, input("made", "interval").value]).toEqual(["Beta", "http://192.0.2.2", "60"])
    expect(sources.at(-1)!.settings.interval).toBe("")
    await saved()
    await userEvent.click(within(input("made", "name").closest("form")!).getByRole("button", { name: "Cancel" }))
    expect(input("made", "interval").value).toBe(sources.at(-1)!.settings.interval)
  })

  it("sends what a poll brought for a field whose typed text was taken back", async () => {
    await show(source("a", "Alpha"))
    await userEvent.type(input("a", "name"), "x")
    await poll((all) => all.map((s) => ({ ...s, name: "Renamed" })))
    await userEvent.type(input("a", "name"), "{Backspace}")
    expect(input("a", "name").value).toBe("Renamed")
    await replace(input("a", "interval"), "60")
    await save("a")
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0].body).toMatchObject({ name: "Renamed", settings: { interval: "60" } })
  })

  it("doesn't bring back someone who left the page while it was saving", async () => {
    await show(source("a", "Alpha"))
    const release = holdSaves()
    await replace(input("a", "name"), "Alpha 2")
    await save("a")
    await userEvent.click(screen.getByRole("link", { name: "Flows" }))
    release()
    await waitFor(() => expect(puts).toHaveLength(1))
    await settle()
    expect(screen.getByText("Flows page")).toBeTruthy()
  })

  it("doesn't take the focus from another form when its save is done", async () => {
    await show(source("a", "Alpha"), source("b", "Beta"))
    await userEvent.click(screen.getByRole("button", { name: /^Beta/ }))
    const release = holdSaves()
    await replace(input("a", "name"), "Alpha 2")
    await save("a")
    await userEvent.click(input("b", "name"))
    release()
    await waitFor(() => expect(puts).toHaveLength(1))
    await settle()
    expect(input("a", "name").value).toBe("Alpha 2")
    expect(document.activeElement).toBe(input("b", "name"))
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

  it("keeps edits when a source of its kind is added, and through the refresh that follows a save", async () => {
    await show(source("a", "Alpha"), source("b", "Beta"))
    await userEvent.click(screen.getByRole("button", { name: /^Beta/ }))
    await replace(input("b", "url"), "http://192.0.2.77")
    await userEvent.click(screen.getByRole("button", { name: /^Add/ }))
    await waitFor(() => expect(input("new", "url")).toBeTruthy())
    await saved()
    await userEvent.type(input("new", "url"), "http://192.0.2.3")
    await userEvent.click(within(input("new", "name").closest("form")!).getByRole("button", { name: "Add" }))
    await waitFor(() => expect(input("made", "url")).toBeTruthy())
    await saved()
    await replace(input("a", "name"), "Alpha 2")
    // The refresh also brings a change someone else made to Beta.
    sources = sources.map((s) => (s.id === "b" ? { ...s, name: "Beta renamed", health: { ...s.health, state: "failing" } } : s))
    await save("a")
    await waitFor(() => expect(input("b", "name").value).toBe("Beta renamed"))
    expect(input("b", "url").value).toBe("http://192.0.2.77")
  })

  it("keeps a key that is shown once through a poll that fails", async () => {
    await show(source("a", "Alpha"))
    await userEvent.type(input("a", "password"), "made-by-flowmon")
    await save("a")
    expect(await screen.findByText("made-by-flowmon")).toBeTruthy()
    onGet = () => Promise.reject(new Error("the store is busy"))
    await poll()
    expect(await screen.findByText("the store is busy", undefined, { timeout: 3000 })).toBeTruthy()
    expect(screen.getByText("made-by-flowmon")).toBeTruthy()
  })
})

describe("a source whose secrets were lost with secret.key", () => {
  const lost = (params?: Record<string, string>): Partial<DataSource> => ({
    enabled: false,
    secretsSet: [],
    health: {
      state: "failing",
      since: "2026-12-01T00:00:00Z",
      lastError: "2026-12-01T00:00:00Z",
      error: "can't be decrypted",
      diagnosis: { code: "secrets_unreadable", params, raw: "can't be decrypted" },
    },
  })

  it("asks to rotate a key Flowmon made, and says the source is still off", async () => {
    served = [...kinds, otlp]
    const told = vi.spyOn(toast, "success")
    await show(source("m", "Mail", { kind: "otlp", settings: { quiet_after: "2h" }, ...lost({ generated: "true" }) }))
    expect(screen.getByText(/Rotate the key, then turn the source on/)).toBeTruthy()
    expect(screen.queryByText(/Enter them again/)).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "Rotate key" }))
    await userEvent.click(await screen.findByRole("button", { name: "Make new key" }))
    expect(await screen.findByText("flm_new")).toBeTruthy()
    expect(told.mock.calls[0][0]).toMatch(/^New key made for Mail\. The source is still off/)
  })

  it("asks for a password someone entered", async () => {
    await show(source("a", "Alpha", lost()))
    expect(screen.getByText(/Enter them again/)).toBeTruthy()
    expect(input("a", "url").value).toBe("http://192.0.2.1")
  })
})
