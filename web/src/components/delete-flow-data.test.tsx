// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { afterEach, beforeEach, expect, it, vi } from "vitest"

import { DeleteFlowData } from "@/components/delete-flow-data"

const fetchMock = vi.fn()
beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    fetchMock.mockReset().mockImplementation(async (url: string, init?: RequestInit) => {
      if (init?.method === "DELETE") return Response.json({ done: true, dropped: ["flows_20261201"] })
      const days = url.includes("olderThanDays=30") ? { days: 0 } : { days: 3, oldest: "2026-12-01T00:00:00Z", newest: "2026-12-03T00:00:00Z" }
      const kinds = new URL(url, "http://x").searchParams.getAll("kind")
      return Response.json(Object.fromEntries(kinds.map((k) => [k, days])))
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const deleted = () => fetchMock.mock.calls.filter(([, i]) => i?.method === "DELETE").map(([url]) => String(url))

it("says what goes before it deletes it, and deletes nothing when nothing is that old", async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <DeleteFlowData />
    </QueryClientProvider>,
  )
  await userEvent.click(screen.getByRole("button", { name: "Delete old data" }))
  const dialog = within(screen.getByRole("dialog"))
  expect((await dialog.findByRole("listitem")).textContent).toMatch(/3 days of raw Flows/)
  await userEvent.click(dialog.getByRole("radio", { name: "Raw Flows and minute Rollups" }))
  await vi.waitFor(() => expect(dialog.getAllByRole("listitem")).toHaveLength(2))

  const days = dialog.getByRole("spinbutton", { name: "Older than (days)" })
  await userEvent.clear(days)
  await userEvent.type(days, "30")
  expect(await dialog.findByText("Nothing is that old.")).toBeTruthy()
  const go = dialog.getByRole<HTMLButtonElement>("button", { name: "Delete old data" })
  expect(go.disabled).toBe(true)

  await userEvent.clear(days)
  await userEvent.type(days, "7")
  await vi.waitFor(() => expect(go.disabled).toBe(false))
  await userEvent.click(go)
  await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  expect(deleted()).toEqual(["/api/flow-store/old?olderThanDays=7&kind=raw&kind=minute"])
})
