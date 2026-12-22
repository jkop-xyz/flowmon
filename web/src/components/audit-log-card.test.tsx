// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AuditLogCard } from "@/components/audit-log-card"
import { TooltipProvider } from "@/components/ui/tooltip"
import { PHONE, stubViewport } from "@/test/viewport"

const summary = "fields: at, enabled, frequency, intro, name, recipients, sections, title, weekday"
const entry = {
  id: "7",
  at: "2026-12-01T10:00:00Z",
  username: "ann",
  clientIp: "192.0.2.9",
  action: "labels:write update",
  targetKind: "devices",
  target: "aa:bb:cc:dd:ee:ff",
  summary,
  outcome: "ok",
}

beforeEach(() => {
  stubViewport(PHONE)
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ entries: [entry], hasMore: false, retentionDays: 90 })))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderCard() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["session"], { username: "ann", permissions: ["read", "users:admin"] })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <TooltipProvider>
          <AuditLogCard />
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe("an audit entry on a phone", () => {
  it("cuts what changed to three lines, and opens in place to all of it, where its IP and target are", async () => {
    renderCard()
    const list = await screen.findByRole("list", { name: "Audit log" })
    const row = within(list).getByRole("button", { name: /Labels/i })
    const text = within(list).getByText(summary)
    expect(text.closest("p")?.className).toContain("line-clamp-3")
    expect(row.getAttribute("aria-expanded")).toBe("false")

    await userEvent.click(row)
    expect(row.getAttribute("aria-expanded")).toBe("true")
    expect(text.closest("p")?.className).not.toContain("line-clamp-3")
    expect(within(list).getByText("192.0.2.9")).toBeTruthy()
    expect(within(list).getByRole("link", { name: /aa:bb:cc:dd:ee:ff/ }).getAttribute("href")).toBe("/devices/aa%3Abb%3Acc%3Add%3Aee%3Aff")
  })
})
