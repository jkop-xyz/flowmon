// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { CollectorStatus, ExporterStatus, InterfacesResponse } from "@/lib/api"
import { legacyExporterPath } from "@/lib/anchors"
import { redirectTarget } from "@/lib/redirects"
import { ExporterPage } from "./exporter-page"
import { SourcesPage } from "./sources-page"
import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"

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
  now: new Date().toISOString(),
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

/** The Interfaces the collector answers with, for the refetch the page makes every few seconds. */
const serveInterfaces = (data: InterfacesResponse) =>
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (!String(url).includes("interfaces")) throw new Error("offline")
      return new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } })
    }),
  )

function GoTo({ to }: { to: string }) {
  const navigate = useNavigate()
  return <button onClick={() => void navigate(to)}>go to {to}</button>
}

let client: QueryClient
/** Replaces the Exporters the page shows, as a refetch would. */
const showExporters = (exporters: ExporterStatus[]) => act(() => client.setQueryData(["exporters"], collector(exporters)))
const showInterfaces = (interfaces: InterfacesResponse) => act(() => client.setQueryData(["interfaces", "198.51.100.1"], interfaces))
/** An Exporter once approved, with Templates that carry interfaces. */
const approvedWithTemplates = () => ({
  ...exporter("approved"),
  templates: [{ options: false, findings: [] }] as unknown as ExporterStatus["templates"],
})

function renderAt(
  url: string,
  exporters: ExporterStatus[],
  interfaces?: InterfacesResponse,
  permissions = ["read", "sources:write", "exporters:write"],
) {
  client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  client.setQueryData(["exporters"], collector(exporters))
  client.setQueryData(["sources"], { kinds: [], sources: [] })
  if (interfaces) client.setQueryData(["interfaces", "198.51.100.1"], interfaces)
  client.setQueryData(["session"], { username: "test", permissions })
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
            <GoTo to="/sources/exporters/198.51.100.2" />
          </ConfirmProvider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("offline"))))
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  stubViewport(DESKTOP)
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

  it("dates its last packet by the server's clock, not the browser's", () => {
    const read = () => within(screen.getByText(/^Last seen/)).getByText(/ago$|^just now$/).textContent
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("wan"))
    const right = read()
    act(() => client.setQueryData(["exporters"], { ...collector([{ ...exporter("approved"), lastSeen: ago(3605) }]), now: ago(3600) }))
    expect(screen.getByText("Healthy")).toBeTruthy()
    expect(read()).toBe(right)
  })

  it("shows an approved Exporter's details with every setting in a closed row", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("wan"))
    expect(screen.getByRole("heading", { name: "Traffic" })).toBeTruthy()
    expect(screen.getByRole("heading", { name: "More, once it works" })).toBeTruthy()
    for (const row of ["Classification", "Classification history", "Counting", "Sampling", "SNMP", "Templates"]) {
      expect(screen.getByRole("button", { name: row }).getAttribute("aria-expanded"), row).toBe("false")
    }
  })

  it("runs the Interfaces step for an Exporter it saw waiting, with the suggested Interface picked", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], ifaces("", true))
    showExporters([approvedWithTemplates()])
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Interfaces/)
    expect(screen.queryByRole("heading", { name: "More, once it works" })).toBeNull()
    const unnamed = screen.getByRole("combobox", { name: "Role of interface 2" })
    expect(within(unnamed).getByText("WAN")).toBeTruthy()
    expect((unnamed as HTMLButtonElement).disabled).toBe(false)
  })

  it("gives each Interface its name and role fields under its row on a phone", () => {
    stubViewport(PHONE)
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], ifaces("", true))
    showExporters([approvedWithTemplates()])
    const list = screen.getByRole("list", { name: "Interfaces" })
    expect(screen.queryByRole("table")).toBeNull()
    expect(within(within(list).getByRole("combobox", { name: "Role of interface 2" })).getByText("WAN")).toBeTruthy()
    expect(within(list).getByRole("textbox", { name: "Name of interface 2" })).toBeTruthy()
  })

  it("saves a name typed on a phone when its row goes away before the field loses focus", async () => {
    stubViewport(PHONE)
    const puts: { url: string; body: unknown }[] = []
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (init?.method !== "PUT") throw new Error("offline")
        puts.push({ url, body: JSON.parse(String(init.body)) })
        return new Response(JSON.stringify(ifaces("", true)), { headers: { "Content-Type": "application/json" } })
      }),
    )
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], ifaces("", true))
    showExporters([approvedWithTemplates()])
    await userEvent.type(screen.getByRole("textbox", { name: "Name of interface 2" }), "ether1-wan")
    cleanup() // as when a turned phone swaps the list for the table: no blur
    await vi.waitFor(() => expect(puts).toHaveLength(1))
    expect(puts).toEqual([{ url: expect.stringMatching(/\/interfaces\/2$/), body: { name: "ether1-wan" } }])
  })

  it("keeps a half-typed name, unsaved, when a refresh of the Exporters fails", async () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], ifaces("", true))
    showExporters([approvedWithTemplates()])
    await userEvent.type(screen.getByRole("textbox", { name: "Name of interface 2" }), "ether1-w")
    await act(async () => {
      await client.refetchQueries({ queryKey: ["exporters"] })
      await new Promise((r) => setTimeout(r, 5))
    })
    expect(screen.getByText(/^Couldn't refresh the Exporter/)).toBeTruthy()
    expect(screen.getByRole<HTMLInputElement>("textbox", { name: "Name of interface 2" }).value).toBe("ether1-w")
    expect(vi.mocked(fetch).mock.calls.filter(([, init]) => init?.method === "PUT")).toEqual([])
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
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], ifaces("", true))
    showExporters([approvedWithTemplates()])
    expect(screen.getByText("With these roles")).toBeTruthy()
    await userEvent.click(screen.getByRole("button", { name: "Save and continue" }))
    const heading = await screen.findByRole("heading", { name: "Check the numbers" })
    expect(puts).toEqual([{ classificationMode: "interface", indexRoles: { "1": "", "2": "wan" } }])
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Check the numbers/)
    // Focus follows the step: it lands on the next step's heading, not on the page body.
    expect(document.activeElement).toBe(heading)
    await userEvent.click(screen.getByRole("button", { name: "Done" }))
    expect(screen.getByRole("heading", { name: "More, once it works" })).toBeTruthy()
  })

  it("hands focus to the Interfaces heading once Approve has gone through", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], ifaces("", true))
    showExporters([approvedWithTemplates()])
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Interfaces" }))
  })

  it("waits on the Interfaces step for the first Flows after approval, which bring the interface numbers", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], { ...ifaces(""), hasInterfaceNumbers: false, interfaces: [] })
    showExporters([approvedWithTemplates()])
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Interfaces/)
    expect(screen.getByText(/Waiting for the first Flows/)).toBeTruthy()
    expect(screen.queryByText("No Flows yet")).toBeNull()
  })

  it("says after a minute that no Flows came, and Skip for now leaves setup for the details", () => {
    vi.useFakeTimers()
    try {
      const none = { ...ifaces(""), hasInterfaceNumbers: false, interfaces: [] }
      serveInterfaces(none)
      renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], none)
      showExporters([{ ...approvedWithTemplates(), lastSeen: new Date(Date.now() - 20_000).toISOString() }])
      // The query cache tells the page on a timer, which is faked here.
      act(() => void vi.advanceTimersByTime(1))
      act(() => void vi.advanceTimersByTime(58_000))
      expect(screen.queryByText("No Flows yet")).toBeNull()
      act(() => void vi.advanceTimersByTime(2_000))
      expect(screen.getByText("No Flows yet")).toBeTruthy()
      expect(screen.getByText(/Last packet/)).toBeTruthy()
      expect(screen.getByText(/flow export is on/)).toBeTruthy()
      fireEvent.click(screen.getByRole("button", { name: "Skip for now" }))
      expect(screen.queryByRole("list", { name: "Setup" })).toBeNull()
      // Templates and SNMP are on the page.
      expect(screen.getByRole("button", { name: "Templates" })).toBeTruthy()
      expect(screen.getByRole("button", { name: "SNMP" })).toBeTruthy()
    } finally {
      vi.useRealTimers()
    }
  })

  it("says no packets yet for an Exporter never seen since the restart, and doesn't call it Healthy", () => {
    vi.useFakeTimers()
    try {
      const none = { ...ifaces(""), hasInterfaceNumbers: false, interfaces: [] }
      serveInterfaces(none)
      renderAt("/sources/exporters/198.51.100.1", [exporter("pending")], none)
      showExporters([{ ...approvedWithTemplates(), seen: false, firstSeen: "0001-01-01T00:00:00Z", lastSeen: "0001-01-01T00:00:00Z" }])
      // The query cache tells the page on a timer, which is faked here.
      act(() => void vi.advanceTimersByTime(1))
      act(() => void vi.advanceTimersByTime(61_000))
      expect(screen.getByText(/No packets yet/)).toBeTruthy()
      expect(screen.getByText("Not seen since Flowmon started")).toBeTruthy()
      expect(screen.queryByText(/First seen/)).toBeNull()
      expect(screen.queryByText("Healthy")).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it("doesn't call an Exporter with Templates but no Flows Healthy", () => {
    renderAt("/sources/exporters/198.51.100.1", [{ ...exporter("approved"), records: 0 }], ifaces("wan"))
    expect(screen.queryByText("Healthy")).toBeNull()
    expect(screen.getByText(/no Flows yet/)).toBeTruthy()
  })

  it("doesn't count the Flows dropped while it waited as Flows arriving", () => {
    renderAt("/sources/exporters/198.51.100.1", [{ ...exporter("approved"), records: 40, pendingDroppedRecords: 40 }], ifaces("wan"))
    expect(screen.queryByText("Healthy")).toBeNull()
    expect(screen.getByText(/no Flows yet/)).toBeTruthy()
  })

  it("starts setup for each Exporter, not once per page", async () => {
    const other = { ...exporter("pending"), address: "198.51.100.2", name: "other" } as ExporterStatus
    renderAt("/sources/exporters/198.51.100.1", [exporter("pending"), other], ifaces("", true))
    showExporters([{ ...approvedWithTemplates(), role: "edge" } as ExporterStatus, other])
    // Done on the first leaves its setup; the next one waiting still starts on Approve.
    showInterfaces(ifaces("wan"))
    await userEvent.click(screen.getByRole("button", { name: "Done" }))
    expect(screen.queryByRole("list", { name: "Setup" })).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "go to /sources/exporters/198.51.100.2" }))
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("other")
    expect(screen.getByRole("listitem", { current: "step" }).textContent).toMatch(/Approve/)
    expect(screen.getByRole("button", { name: "Approve" })).toBeTruthy()
  })

  it("stays in the details when the WAN is removed there, with the Classification row flagged", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("wan"))
    expect(screen.queryByRole("list", { name: "Setup" })).toBeNull()
    showInterfaces(ifaces(""))
    expect(screen.queryByRole("list", { name: "Setup" })).toBeNull()
    expect(screen.getByRole("heading", { name: "More, once it works" })).toBeTruthy()
    expect(screen.getAllByText("No WAN marked").length).toBeGreaterThan(0)
    expect(screen.getByRole("button", { name: "Classification" })).toBeTruthy()
  })

  it("reopens an approved Exporter with no WAN in the details, with the Classification row flagged", () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces(""))
    expect(screen.queryByRole("list", { name: "Setup" })).toBeNull()
    expect(screen.getByRole("heading", { name: "More, once it works" })).toBeTruthy()
    expect(screen.getAllByText("No WAN marked").length).toBeGreaterThan(0)
  })

  it("continues the setup of an Exporter approved elsewhere when opened with ?setup", () => {
    renderAt("/sources/exporters/198.51.100.1?setup", [exporter("approved")], ifaces(""))
    expect(screen.getByRole("list", { name: "Setup" })).toBeTruthy()
    expect(screen.queryByRole("heading", { name: "More, once it works" })).toBeNull()
  })

  it("lets a viewer open every row, with the forms in them read-only", async () => {
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], ifaces("wan"), ["read"])
    for (const row of ["Classification", "Classification history", "Counting", "Sampling"]) {
      const trigger = screen.getByRole("button", { name: row })
      expect(trigger.closest("fieldset[disabled]"), `${row} trigger`).toBeNull()
      await userEvent.click(trigger)
      expect(trigger.getAttribute("aria-expanded"), row).toBe("true")
      expect(trigger.closest("[data-slot=collapsible]")!.querySelector("fieldset[disabled]"), `${row} form`).toBeTruthy()
    }
  })

  it("hints that a WAN held only by its number should be named", () => {
    const unnamed = ifaces("", false, "wan")
    renderAt("/sources/exporters/198.51.100.1", [exporter("approved")], unnamed)
    fireEvent.click(screen.getByRole("button", { name: "Classification" }))
    expect(screen.getByText("Name it, or add SNMP, so it survives a reconnect")).toBeTruthy()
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

  it("carries the hash and the path apart, for the router to use", () => {
    expect(legacyExporterPath("#exporter-198.51.100.1")).toEqual({ pathname: "/sources/exporters/198.51.100.1", hash: "" })
    expect(legacyExporterPath("#classification-history-198.51.100.1")).toEqual({
      pathname: "/sources/exporters/198.51.100.1",
      hash: "#classification-history-198.51.100.1",
    })
  })

  it("keeps the query string on the way to the page", () => {
    renderAt("/sources?x=1#exporter-198.51.100.1", [exporter("approved")], ifaces("wan"))
    expect(screen.getByLabelText("where").textContent).toBe("/sources/exporters/198.51.100.1")
  })

  it("leaves every other hash alone", () => {
    expect(legacyExporterPath("#kind-adguard")).toBeUndefined()
    expect(legacyExporterPath("#exporters")).toBeUndefined()
    expect(redirectTarget("/exporters", "?exporter=198.51.100.1", "#classification-history-198.51.100.1")).toBe(
      "/sources?exporter=198.51.100.1#classification-history-198.51.100.1",
    )
  })
})

describe("the Exporters row", () => {
  it("tells whether an Exporter is receiving by the server's clock", async () => {
    renderAt("/sources?exporter=198.51.100.1", [])
    act(() => client.setQueryData(["exporters"], { ...collector([{ ...exporter("approved"), lastSeen: ago(3605) }]), now: ago(3600) }))
    await userEvent.click(screen.getByRole("button", { name: /^Exporters/ }))
    expect(screen.getByText("Healthy")).toBeTruthy()
  })

  it("lists an Exporter waiting for approval whichever one is picked", async () => {
    renderAt("/sources?exporter=198.51.100.1", [
      exporter("approved"),
      { ...exporter("pending"), address: "198.51.100.2", name: "attic" },
      { ...exporter("approved"), address: "198.51.100.3", name: "shed" },
    ])
    await userEvent.click(screen.getByRole("button", { name: /^Exporters/ }))
    expect(screen.getByRole("link", { name: /^attic/ })).toBeTruthy()
    expect(screen.getByRole("link", { name: /^edge-router/ })).toBeTruthy()
    expect(screen.queryByRole("link", { name: /^shed/ })).toBeNull()
  })
})
