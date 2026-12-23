// @vitest-environment jsdom
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import type { ReactNode } from "react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AuditLogCard } from "@/components/audit-log-card"
import { PublicURLRow } from "@/components/collection-settings"
import { ClassificationHistory } from "@/components/classification-history"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import { classificationHistoryId } from "@/lib/anchors"
import { clockTime } from "@/lib/format"
import { classificationHistoryQuery, exportersQuery, healthQuery, settingsQuery } from "@/lib/queries"
import { createQueryClient } from "@/lib/query-client"
import { ExportersRow } from "@/pages/exporters-page"
import { DESKTOP, stubViewport } from "@/test/viewport"

type Answer = () => Response | Promise<Response>
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })
const busy: Answer = () => json({ error: "the store is busy" }, 500)
const gone: Answer = () => Promise.reject(new TypeError("Failed to fetch"))

/** What each path answers; anything else can't be reached. */
let answers: Record<string, Answer>
let client: QueryClient

beforeEach(() => {
  answers = {}
  stubViewport(DESKTOP)
  Element.prototype.scrollIntoView = vi.fn()
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("fetch", vi.fn(async (url: string) => (answers[String(url).split("?")[0]] ?? gone)()))
  client = createQueryClient()
  // Retrying is not what is tested, and waits a second each time.
  client.setDefaultOptions({ queries: { retry: false } })
  client.setQueryData(["session"], { username: "ann", permissions: ["read", "settings:write", "exporters:write", "users:admin"] })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

/** Opened by hand, since a link's arrival moves the focus a frame later, away from what is typed. */
const show = async (ui: ReactNode, row?: RegExp, at = "/") => {
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>
        <TooltipProvider>
          <ConfirmProvider>{ui}</ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  if (row) await userEvent.click(screen.getByRole("button", { name: row }))
}

describe("a refresh that fails", () => {
  const settings = { publicUrl: { value: "https://flowmon.example.org", locked: false, env: "FLOWMON_PUBLIC_URL" } }

  it("keeps what is typed in a settings form, and says from when the data is", async () => {
    answers["/api/settings"] = () => json(settings)
    await show(<PublicURLRow />, /^Public URL/)
    const field = await screen.findByRole<HTMLInputElement>("textbox")
    await userEvent.type(field, "/typed")
    const loaded = client.getQueryState(settingsQuery().queryKey)!.dataUpdatedAt

    answers["/api/settings"] = busy
    await act(() => client.refetchQueries({ queryKey: settingsQuery().queryKey }))
    expect(await screen.findByText("the store is busy")).toBeTruthy()
    expect(screen.getByText(`Couldn't refresh the settings, so this is from ${clockTime(loaded)}`)).toBeTruthy()
    expect(screen.getByRole<HTMLInputElement>("textbox").value).toBe("https://flowmon.example.org/typed")

    answers["/api/settings"] = () => json(settings)
    await act(() => client.refetchQueries({ queryKey: settingsQuery().queryKey }))
    await waitFor(() => expect(screen.queryByText("the store is busy")).toBeNull())
    expect(screen.getByRole<HTMLInputElement>("textbox").value).toBe("https://flowmon.example.org/typed")
  })

  it("leaves it to the layout to say so while Flowmon can't be reached", async () => {
    answers["/api/settings"] = () => json(settings)
    await show(<PublicURLRow />, /^Public URL/)
    await userEvent.type(await screen.findByRole("textbox"), "/typed")

    answers = {}
    await act(async () => {
      await client.fetchQuery(healthQuery()).catch(() => {})
      await client.refetchQueries({ queryKey: settingsQuery().queryKey })
    })
    await waitFor(() => expect(client.getQueryState(settingsQuery().queryKey)!.status).toBe("error"))
    expect(screen.queryByRole("alert")).toBeNull()
    expect(screen.getByRole<HTMLInputElement>("textbox").value).toBe("https://flowmon.example.org/typed")
  })

  it("keeps the list of Exporters", async () => {
    answers["/api/exporters"] = () =>
      json({ now: new Date().toISOString(), listeners: [], started: new Date().toISOString(), exporters: [{ address: "192.0.2.1", name: "Core", approval: "ignored", seen: true, lastSeen: new Date().toISOString() }] })
    await show(<ExportersRow />, /^Exporters/)
    expect(await screen.findByRole("link", { name: "Core, open its page" })).toBeTruthy()
    answers["/api/exporters"] = busy
    await act(() => client.refetchQueries({ queryKey: exportersQuery().queryKey }))
    expect(await screen.findByText("the store is busy")).toBeTruthy()
    expect(screen.getByRole("link", { name: "Core, open its page" })).toBeTruthy()
  })

  it("doesn't take the focus back to a linked list once it is over", async () => {
    const address = "192.0.2.1"
    const { queryKey } = classificationHistoryQuery(address)
    const url = `/api/exporters/${address}/classification-changes`
    answers[url] = () => json({ changes: [] })
    await show(<ClassificationHistory address={address} />, undefined, `/#${classificationHistoryId(address)}`)
    await waitFor(() => expect(document.activeElement?.id).toBe(classificationHistoryId(address)))
    ;(document.activeElement as HTMLElement).blur()

    answers[url] = busy
    await act(() => client.refetchQueries({ queryKey }))
    expect(await screen.findByText("the store is busy")).toBeTruthy()
    answers[url] = () => json({ changes: [] })
    await act(() => client.refetchQueries({ queryKey }))
    await waitFor(() => expect(screen.queryByText("the store is busy")).toBeNull())
    await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))
    expect(document.activeElement).toBe(document.body)
  })

  it("keeps what is loaded when Load more fails, and says why at the button", async () => {
    const entry = { id: "7", at: "2026-12-01T10:00:00Z", username: "ann", clientIp: "192.0.2.9", action: "labels:write update", targetKind: "devices", target: "02:00:5e:00:00:01", summary: "fields: name", outcome: "ok" }
    answers["/api/audit"] = () => json({ entries: [entry], hasMore: true, retentionDays: 90 })
    await show(<AuditLogCard />)
    expect(await screen.findByText("fields: name")).toBeTruthy()
    answers["/api/audit"] = busy
    await userEvent.click(screen.getByRole("button", { name: "Load more" }))
    expect((await screen.findByText("the store is busy")).previousElementSibling).toBe(screen.getByRole("button", { name: "Load more" }))
    expect(screen.getByText("fields: name")).toBeTruthy()
    expect(screen.queryByText(/^Couldn't refresh/)).toBeNull()
  })
})
