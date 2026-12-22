// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render } from "@testing-library/react"
import { MemoryRouter, Route, Routes } from "react-router"
import { afterEach, beforeEach, describe, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { Permission } from "@/lib/auth"
import { LocalHostsPage } from "@/pages/devices-page"
import { RemoteIPsPage } from "@/pages/remote-ips-page"
import { expectPhoneRowsLinkLikeDesktop } from "@/test/row-links"

const iso = "2026-01-01T00:00:00Z"
const bytes = { receivedBytes: 1, sentBytes: 2, internalBytes: 0, totalBytes: 3, protocol: 0, servicePort: 0 }
const top = {
  from: iso,
  to: iso,
  source: { kind: "raw" },
  totalBytes: 6,
  estimatedBytes: 0,
  items: [
    { ...bytes, host: "192.0.2.7", mac: "02:00:5e:00:00:07", vendor: "Acme", lastSeen: iso },
    { ...bytes, host: "192.0.2.8" },
  ],
}

/** What the server answers, by path. Anything else is a 404. */
const routes: [RegExp, unknown][] = [
  [/^\/api\/overview\/top$/, { result: top, incompleteFrom: iso }],
  [
    /^\/api\/devices\/quiet$/,
    { devices: [{ mac: "02:00:5e:00:00:09", vendor: "Quiet Co", address: "192.0.2.9", lastSeen: iso }] },
  ],
  [
    /^\/api\/host-labels$/,
    { labels: [{ id: "1", prefix: "192.0.2.0/28", name: "Printers", createdAt: iso, updatedAt: iso }] },
  ],
  [
    /^\/api\/remote-ips$/,
    {
      result: {
        from: iso,
        to: iso,
        source: "raw",
        approximate: false,
        totalBytes: 9,
        otherBytes: 0,
        estimatedBytes: 0,
        items: [
          {
            remoteIp: "203.0.113.5",
            country: "NL",
            receivedBytes: 4,
            sentBytes: 5,
            totalBytes: 9,
            flows: 2,
            localHosts: 1,
          },
        ],
      },
      incompleteFrom: iso,
    },
  ],
]

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) => {
      const path = String(url).split("?")[0]
      const hit = routes.find(([re]) => re.test(path))
      return Promise.resolve(
        new Response(JSON.stringify(hit ? hit[1] : { error: "not in this test" }), {
          status: hit ? 200 : 404,
          headers: { "Content-Type": "application/json" },
        }),
      )
    }),
  )
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderAt(path: string, permissions: Permission[]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["session"], { username: "ann", permissions })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <TooltipProvider>
          <ConfirmProvider>
            <Routes>
              <Route path="/devices" element={<LocalHostsPage />} />
              <Route path="/remote" element={<RemoteIPsPage />} />
            </Routes>
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe("a list page's rows link to the same place on a phone and on a desktop", () => {
  it("Devices, with a quiet Device among them", async () => {
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/devices", ["read"]), "Devices")
  })

  it("Local Hosts", async () => {
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/devices?by=address", ["read"]), "Local Hosts")
  })

  it("Host Labels, for someone who can't change them", async () => {
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/devices", ["read"]), "Host Labels")
  })

  it("Remote IPs", async () => {
    await expectPhoneRowsLinkLikeDesktop(() => renderAt("/remote", ["read"]), "Remote IPs")
  })
})
