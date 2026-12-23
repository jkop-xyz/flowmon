// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, expect, it, vi } from "vitest"

import { DomainsCard } from "@/components/domains-card"
import { TooltipProvider } from "@/components/ui/tooltip"

const iso = "2026-01-01T00:00:00Z"
const item = { receivedBytes: 1, sentBytes: 2, totalBytes: 3, flows: 1, localHosts: 1, devices: 1 }
const result = {
  from: iso,
  to: iso,
  source: "minute",
  items: [
    { ...item, registrable: "example.com" },
    { ...item, registrable: "" },
  ],
  totalBytes: 6,
  count: 1,
}

beforeEach(() => {
  vi.stubGlobal("fetch", (url: string) =>
    Promise.resolve(new Response(JSON.stringify(String(url).startsWith("/api/domains") ? { result, incompleteFrom: iso } : {}))),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const flowLinks = async (host: string) => {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <TooltipProvider>
          <DomainsCard host={host} />
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  await screen.findByText("example.com")
  return screen
    .getAllByRole("link")
    .map((a) => new URL(a.getAttribute("href")!, "http://flowmon.example"))
    .filter((u) => u.pathname === "/flows")
    .map((u) => [u.searchParams.get("domain"), u.searchParams.get("host"), u.searchParams.get("device")])
}

it("opens a Device's domains in the Flow Explorer filtered by that Device", async () => {
  const mac = "aa:bb:cc:dd:ee:ff"
  expect(await flowLinks(`device:${mac}`)).toEqual([
    ["example.com", null, mac],
    ["-", null, mac],
  ])
})

it("opens a Local Host's domains filtered by its address", async () => {
  expect(await flowLinks("192.0.2.7")).toEqual([
    ["example.com", "192.0.2.7", null],
    ["-", "192.0.2.7", null],
  ])
})
