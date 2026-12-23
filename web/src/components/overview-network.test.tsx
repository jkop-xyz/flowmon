// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, expect, it, vi } from "vitest"

import { UsageNowCard } from "@/components/overview-network"

const phone = "3c:5a:b4:00:00:01"

beforeEach(() => {
  const devices = [
    { mac: phone, host: "192.168.88.44", inBps: 0, outBps: 9e6 },
    { host: "192.168.88.44", inBps: 0, outBps: 5e6 },
    { mac: "3c:5a:b4:00:00:02", host: "192.168.88.45", inBps: 0, outBps: 1e6 },
  ]
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) => {
      const body = String(url).startsWith("/api/overview/now") ? { from: "", to: "", devices, domains: [] } : { sources: [], kinds: [], names: {} }
      return Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }))
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it("tells rows with the same address apart by their MAC, and leaves the others alone", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["session"], { username: "ann", permissions: ["read"] })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <UsageNowCard />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  expect(await screen.findByText(phone)).toBeTruthy()
  expect(screen.getByText(/unknown MAC/)).toBeTruthy()
  expect(screen.queryByText(/3c:5a:b4:00:00:02/)).toBeNull()
})
