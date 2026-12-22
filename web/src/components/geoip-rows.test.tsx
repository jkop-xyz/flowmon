// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { RowList } from "@/components/collapsible-row"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { GeoIPRows } from "@/components/geoip-settings"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { GeoIPStatus } from "@/lib/api"
import type { Permission } from "@/lib/auth"

const updated = new Date(Date.now() - 3 * 86_400_000).toISOString()
const loaded: GeoIPStatus = {
  downloadsEnabled: true,
  maxMindConfigured: false,
  locks: { download: false, maxMind: false },
  downloading: false,
  dir: "geoip",
  databases: [
    { kind: "country", source: "dbip", type: "DBIP-Country-Lite", path: "a.mmdb", updatedAt: updated },
    { kind: "asn", source: "dbip", type: "DBIP-ASN-Lite", path: "b.mmdb", updatedAt: updated },
  ],
  warnings: [],
}

let puts: unknown[] = []
beforeEach(() => {
  puts = []
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string, init?: RequestInit) => {
      if (url === "/api/geoip" && init?.method === "PUT") {
        const body = JSON.parse(String(init.body))
        puts.push(body)
        return Promise.resolve(new Response(JSON.stringify({ ...loaded, downloadsEnabled: body.download })))
      }
      return new Promise(() => {})
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderRows(status: GeoIPStatus, permissions: Permission[] = ["read", "settings:write"]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  client.setQueryData(["session"], { username: "ann", permissions })
  client.setQueryData(["geoip"], status)
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <TooltipProvider>
          <ConfirmProvider>
            <RowList>
              <GeoIPRows />
            </RowList>
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const expanded = (name: string) => screen.getByRole("button", { name }).getAttribute("aria-expanded")

describe("the GeoIP rows", () => {
  it("are closed with each database's source and age, download on or off, and the account", () => {
    renderRows(loaded)
    for (const name of ["Databases", "Download databases", "MaxMind GeoLite2 account"])
      expect(expanded(name)).toBe("false")
    expect(screen.getByText("DB-IP Lite")).toBeTruthy()
    expect(screen.getByText(/3 d|3 days/)).toBeTruthy()
    expect(screen.getByText("On")).toBeTruthy()
    expect(screen.getByText("Not set")).toBeTruthy()
  })

  it("open the databases by itself when one isn't loaded", () => {
    renderRows({ ...loaded, databases: [loaded.databases[0], { kind: "asn" }] })
    expect(expanded("Databases")).toBe("true")
    expect(screen.getAllByText("ASN Owners not loaded").length).toBeGreaterThan(0)
    expect(expanded("Download databases")).toBe("false")
  })

  it("turn downloads off from the closed row", async () => {
    renderRows(loaded)
    await userEvent.click(screen.getByRole("switch", { name: "Download databases" }))
    await waitFor(() => expect(puts).toEqual([{ download: false }]))
    expect(expanded("Download databases")).toBe("false")
  })

  it("show a Viewer the summaries without the switch", () => {
    renderRows(loaded, ["read"])
    expect(screen.queryByRole("switch")).toBeNull()
    expect(screen.getByText("On")).toBeTruthy()
  })

  it("lock a setting an environment variable sets", () => {
    renderRows({ ...loaded, maxMindConfigured: true, locks: { download: true, maxMind: true } })
    expect(screen.getAllByLabelText("Set by an environment variable")).toHaveLength(2)
    expect((screen.getByRole("switch", { name: "Download databases" }) as HTMLButtonElement).disabled).toBe(true)
  })
})
