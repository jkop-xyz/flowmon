// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes, useLocation } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { CollectorStatus, ExporterStatus, InterfacesResponse } from "@/lib/api"
import { legacyExporterPath } from "@/lib/anchors"
import { redirectTarget } from "@/lib/redirects"
import { ExporterPage } from "./exporter-page"
import { SourcesPage } from "./sources-page"

const now = Date.now()
const ago = (seconds: number) => new Date(now - seconds * 1000).toISOString()
const exporter = (approval: ExporterStatus["approval"]) =>
  ({
    address: "198.51.100.1",
    approval,
    seen: true,
    name: "edge-router",
    role: "edge",
    classificationMode: approval === "approved" ? "interface" : "",
    firstSeen: ago(86400),
    lastSeen: ago(5),
    lastSource: "198.51.100.1",
    observationDomains: [],
    deviations: [],
    templates: [],
    templateCount: 0,
    findings: [],
    timing: null,
    sampling: null,
    subnets: [],
    samplingRate: 0,
    multiplePoints: false,
    pendingDroppedRecords: 0,
    ignoredDatagrams: 0,
    datagrams: 5,
    bytes: 10,
    messages: 5,
    records: 7,
    counting: null,
  }) as unknown as ExporterStatus
const collector = (exporters: ExporterStatus[]): CollectorStatus => ({
  listeners: [],
  started: ago(99999),
  droppedOverExporterLimit: 0,
  maxExporters: 64,
  droppedOverPendingLimit: 0,
  maxPending: 16,
  droppedNewExporterRate: 0,
  exporters,
})
const ifaces = (role: string, suggested = false, role2 = ""): InterfacesResponse =>
  ({
    classificationMode: "interface",
    hasInterfaceNumbers: true,
    changes: [],
    reprocess: { running: false },
    reprocessFrom: ago(1000),
    interfaces: [
      { index: 1, name: "ether1", role, flowsIn: 0, flowsOut: 0, bytesIn: 0, bytesOut: 0 },
      { index: 2, name: "", role: role2, suggestedWan: suggested, flowsIn: 0, flowsOut: 0, bytesIn: 0, bytesOut: 0 },
    ],
  }) as unknown as InterfacesResponse

function Where() {
  const { pathname, hash } = useLocation()
  return <output aria-label="where">{pathname + hash}</output>
}

function renderAt(url: string, exporters: ExporterStatus[], interfaces?: InterfacesResponse) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["exporters"], collector(exporters))
  client.setQueryData(["sources"], { kinds: [], sources: [] })
  if (interfaces) client.setQueryData(["interfaces", "198.51.100.1"], interfaces)
  client.setQueryData(["session"], { username: "test", permissions: ["read", "sources:write", "exporters:write"] })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[url]}>
        <TooltipProvider>
          <ConfirmProvider>
            <Routes>
              <Route path="/sources" element={<SourcesPage />} />
              <Route path="/sources/exporters/:address" element={<ExporterPage />} />
            </Routes>
            <Where />
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("offline"))))
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
  Element.prototype.scrollIntoView = vi.fn()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("an Exporter's page", () => {
  it("names the Exporter as its heading, with its address and status under it", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("wan"))
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("edge-router")
    expect(screen.getByText("Exporter")).toBeTruthy()
    expect(screen.getByText("198.51.100.1")).toBeTruthy()
    expect(screen.getByText("Healthy")).toBeTruthy()
  })

  it("shows an approved Exporter's details with every setting in a closed row", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("wan"))
    expect(screen.getByRole("heading", { name: "Traffic" })).toBeTruthy()
    expect(screen.getByRole("heading", { name: "More, once it works" })).toBeTruthy()
    for (const row of ["Classification", "Classification history", "Counting", "Sampling", "SNMP", "Templates"]) {
      expect(screen.getByRole("button", { name: row }).getAttribute("aria-expanded"), row).toBe("false")
    }
  })

  it("opens on the Interfaces step while no Interface is WAN, with the suggested one picked", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("", true))
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Interfaces/)
    expect(screen.queryByRole("heading", { name: "More, once it works" })).toBeNull()
    const unnamed = screen.getByRole("combobox", { name: "Role of interface 2" })
    expect(within(unnamed).getByText("WAN")).toBeTruthy()
    expect((unnamed as HTMLButtonElement).disabled).toBe(false)
  })

  it("sets a WAN on an Interface with no name, by its number, then checks the numbers and switches to the details", async () => {
    const puts: unknown[] = []
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init?: RequestInit) => {
        if (init?.method !== "PUT") throw new Error("offline")
        puts.push(JSON.parse(String(init.body)))
        return new Response(JSON.stringify(ifaces("", true, "wan")), { headers: { "Content-Type": "application/json" } })
      }),
    )
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("", true))
    expect(screen.getByText("With these roles")).toBeTruthy()
    await userEvent.click(screen.getByRole("button", { name: "Save and continue" }))
    await screen.findByRole("heading", { name: "Check the numbers" })
    expect(puts).toEqual([{ classificationMode: "interface", indexRoles: { "1": "", "2": "wan" } }])
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Check the numbers/)
    await userEvent.click(screen.getByRole("button", { name: "Done" }))
    expect(screen.getByRole("heading", { name: "More, once it works" })).toBeTruthy()
  })

  it("waits on the Interfaces step for the first Flows after approval, which bring the interface numbers", () => {
    const waiting = {
      ...exporter("approved"),
      templates: [{ options: false, findings: [] }] as unknown as ExporterStatus["templates"],
    }
    renderAt("/sources/exporters/198.51.100.1", [waiting], { ...ifaces(""), hasInterfaceNumbers: false, interfaces: [] })
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Interfaces/)
    expect(screen.getByText(/Waiting for the first Flows/)).toBeTruthy()
  })

  it("goes straight to the details when a WAN is marked", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("wan"))
    expect(screen.queryByRole("list", { name: "Setup" })).toBeNull()
  })

  it("starts a waiting Exporter on the Approve step and asks before approving", async () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")])
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Approve/)
    expect(screen.queryByRole("heading", { name: "More, once it works" })).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "Approve" }))
    expect(screen.getByRole("alertdialog").textContent).toMatch(/Only approve addresses you recognise/)
  })

  it("says so when no Exporter has the address", () => {
    renderAt("/sources/exporters/203.0.113.9", [exporter("approved")])
    expect(screen.getByText("No Exporter at this address")).toBeTruthy()
  })
})

describe("an old link to an Exporter", () => {
  it.each([
    ["/sources#exporter-198.51.100.1", "/sources/exporters/198.51.100.1"],
    ["/sources#exporter-2001%3Adb8%3A%3A1", "/sources/exporters/2001:db8::1"],
    ["/sources#classification-history-198.51.100.1", "/sources/exporters/198.51.100.1#classification-history-198.51.100.1"],
  ])("%s lands on the page", (from, lands) => {
    renderAt(from, [exporter("approved")], ifaces("wan"))
    expect(screen.getByLabelText("where").textContent).toBe(lands)
    // The page itself answers: for an address Flowmon has not heard from, it says so.
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe(lands.includes("198.51.100.1") ? "edge-router" : "Exporter")
  })

  it("opens the classification history it points at", () => {
    renderAt("/sources#classification-history-198.51.100.1", [exporter("approved")], ifaces("wan"))
    expect(screen.getByRole("button", { name: "Classification history" }).getAttribute("aria-expanded")).toBe("true")
  })

  it("leaves every other hash alone", () => {
    expect(legacyExporterPath("#kind-adguard")).toBeUndefined()
    expect(legacyExporterPath("#exporters")).toBeUndefined()
    expect(redirectTarget("/exporters", "?exporter=198.51.100.1", "#classification-history-198.51.100.1")).toBe(
      "/sources?exporter=198.51.100.1#classification-history-198.51.100.1",
    )
  })
})
