// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ActivityTab } from "@/components/notification-activity"
import type { NotificationEvent } from "@/lib/api"

const event = (n: number, over: Partial<NotificationEvent> = {}): NotificationEvent => ({
  id: `e${n}`,
  time: new Date(Date.now() - n * 60_000).toISOString(),
  rule: "dns_bypass",
  ruleName: "DNS bypass",
  kind: "bypass",
  kindLabel: "DNS bypasses AdGuard Home",
  subject: "02:00:00:00:00:01",
  title: "Phone bypasses AdGuard Home",
  body: `Phone sent DNS to 198.51.100.${n} instead of AdGuard Home (1 Flow).`,
  deliveries: [],
  ...over,
})

const events = [
  event(1),
  event(2),
  event(3),
  event(4, { rule: "source_unhealthy", kind: "unhealthy", kindLabel: "Data Source failing", subject: "s1", title: "Old AP is failing", body: "Port clash" }),
]

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200 })
      if (url.includes("/api/notifications/events")) return json({ events, total: events.length })
      if (url.includes("/rules") || url.includes("/mutes")) return json([])
      return json({ labels: {} })
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderActivity() {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <ActivityTab />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe("Activity", () => {
  it("groups repeats of one Rule and subject into a line that expands to the list", async () => {
    renderActivity()
    const group = await screen.findByRole("button", { name: /Phone bypassed AdGuard Home 3× to 3 addresses/ })
    expect(screen.queryByText(/sent DNS to 198.51.100.2/)).toBeNull()
    await userEvent.click(group)
    expect(screen.getByText(/sent DNS to 198.51.100.2/)).toBeTruthy()
    // The failing Data Source is one Event, so it stays a card of its own.
    expect(screen.getByText("Old AP is failing")).toBeTruthy()
  })

  it("keeps only the problems with the filter on", async () => {
    renderActivity()
    await screen.findByText("Old AP is failing")
    await userEvent.click(screen.getByRole("switch", { name: "Problems only" }))
    expect(screen.getByText("Old AP is failing")).toBeTruthy()
    expect(screen.queryByText(/bypassed AdGuard Home/)).toBeNull()
  })
})
