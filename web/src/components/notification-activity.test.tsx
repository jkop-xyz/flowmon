// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ActivityFeed } from "@/components/notification-activity"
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

let events = [
  event(1),
  event(2),
  event(3),
  event(4, { rule: "source_unhealthy", kind: "unhealthy", kindLabel: "Data Source failing", subject: "s1", title: "Old AP is failing", body: "Port clash" }),
]

const all = events
const requested: string[] = []

/** What the server does with `problems`, `limit` and `offset`. */
function serve(url: string) {
  const q = new URL(url, "http://x").searchParams
  const matching = q.get("problems") === "1" ? events.filter((e) => e.kind === "unhealthy" || e.deliveries.some((d) => d.state === "failed")) : events
  const offset = Number(q.get("offset") ?? 0)
  return { events: matching.slice(offset, offset + Number(q.get("limit") ?? 50)), total: matching.length }
}

beforeEach(() => {
  events = all
  requested.length = 0
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200 })
      if (url.includes("/api/notifications/events")) {
        requested.push(url)
        return json(serve(url))
      }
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
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ActivityFeed />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return client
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

  it("asks the server for the problems, not the newest page filtered here", async () => {
    renderActivity()
    await screen.findByText("Old AP is failing")
    await userEvent.click(screen.getByRole("switch", { name: "Problems only" }))
    await screen.findByText("1 of 1 problems")
    expect(requested.at(-1)).toContain("problems=1")
  })

  it("pages past the API's limit with an offset", async () => {
    events = Array.from({ length: 450 }, (_, i) => event(i + 1, { subject: `02:00:00:00:00:${i}`, title: `Event ${i + 1}` }))
    renderActivity()
    await screen.findByText("200 of 450")
    await userEvent.click(screen.getByRole("button", { name: "Show more" }))
    await screen.findByText("400 of 450")
    expect(requested.at(-1)).toContain("offset=200")
    await userEvent.click(screen.getByRole("button", { name: "Show more" }))
    await screen.findByText("450 of 450")
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull()
  })

  it("keeps an open group open, with focus, when a new Event joins it", async () => {
    const client = renderActivity()
    const group = await screen.findByRole("button", { name: /Phone bypassed AdGuard Home 3× to 3 addresses/ })
    await userEvent.click(group)
    group.focus()
    events = [event(0), ...all]
    await act(() => client.invalidateQueries({ queryKey: ["notification-events"] }))
    const grown = await screen.findByRole("button", { name: /Phone bypassed AdGuard Home 4× to 4 addresses/ })
    expect(grown).toBe(group)
    expect(grown.getAttribute("aria-expanded")).toBe("true")
    expect(document.activeElement).toBe(grown)
  })
})
