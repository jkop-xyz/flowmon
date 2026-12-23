// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import type { ReactNode } from "react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { DeviceLink } from "@/components/log-links"
import { LocalHostName, NamedExporter, NamedHost, NamedRemote, NamedSource } from "@/components/named"
import type { HostName } from "@/lib/api"
import { expectLinksCarryOnlyShared, sharedQuery, strayQuery } from "@/test/in-app-links"
import { expectNoInternalIds } from "@/test/no-internal-ids"

const fetchMock = vi.fn()
const json = (body: unknown) => Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }))
const calls = (path: string) => fetchMock.mock.calls.map(([url]) => String(url)).filter((u) => u.startsWith(path))

/** Answers the name endpoints from these tables, by the address asked for. */
function serve({ hosts = {}, remotes = {}, labels = {} }: { hosts?: Record<string, HostName>; remotes?: Record<string, HostName>; labels?: Record<string, string> }) {
  fetchMock.mockImplementation((url: string) => {
    const asked = new URL(url, "http://x").searchParams
    const pick = (table: Record<string, HostName>, param: string) =>
      Object.fromEntries(asked.getAll(param).flatMap((a) => (table[a] ? [[a, table[a]]] : [])))
    if (url.startsWith("/api/host-names")) return json({ names: pick(hosts, "host") })
    if (url.startsWith("/api/reverse-dns")) return json({ names: pick(remotes, "ip") })
    if (url.startsWith("/api/device-labels")) return json({ labels })
    return json({})
  })
}

const syslog = { id: "68ad50c30b7d1e7e", kind: "syslog", name: "Network devices", enabled: true, settings: {}, created: "", secretsSet: [], locked: false, health: { state: "ok", since: "" } }

let client: QueryClient | undefined

function renderWith(ui: ReactNode, at = "/") {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(["exporters"], { exporters: [{ address: "192.0.2.1", name: "edge-router" }, { address: "192.0.2.2", name: "" }] })
  client.setQueryData(["sources"], { kinds: [{ name: "syslog", title: "Syslog", category: "logs", description: "", fields: [] }], sources: [syslog] })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock.mockReset())
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("a log line's Device", () => {
  const device = { mac: "02:00:5e:00:00:20", vendor: "Acme" }

  it("is called what its own page calls it: by reverse DNS before its vendor", async () => {
    serve({ hosts: { "192.0.2.20": { name: "vpn.example.com", source: "dns", status: "resolved" } } })
    renderWith(<DeviceLink device={device} sender="192.0.2.20" />)
    const link = await screen.findByRole("link", { name: "vpn.example.com" })
    expect(link.getAttribute("href")).toBe(`/devices/${device.mac}`)
  })

  it("falls back to its vendor", async () => {
    serve({ hosts: { "192.0.2.20": { status: "none" } } })
    renderWith(<DeviceLink device={device} sender="192.0.2.20" />)
    expect(await screen.findByRole("link", { name: "Acme device" })).toBeTruthy()
  })
})

describe("NamedHost", () => {
  const mac = "02:00:5e:00:00:20"

  it("names an address by its Device's name first", async () => {
    serve({
      hosts: { "192.0.2.20": { name: "Desk", source: "label", status: "resolved", device: { mac, vendor: "Acme" } } },
      labels: { [mac]: "Mail server" },
    })
    renderWith(<NamedHost address="192.0.2.20" />)
    const link = await screen.findByRole("link", { name: "Mail server, 192.0.2.20" })
    expect(link.getAttribute("href")).toBe(`/devices/${mac}`)
  })

  it("then by its Host Label, then reverse DNS", async () => {
    serve({
      hosts: {
        "192.0.2.21": { name: "Desk", source: "label", status: "resolved", device: { mac, vendor: "Acme" } },
        "192.0.2.22": { name: "printer.lan", source: "dns", status: "resolved" },
      },
    })
    renderWith(
      <>
        <NamedHost address="192.0.2.21" />
        <NamedHost address="192.0.2.22" />
      </>,
    )
    expect(await screen.findByRole("link", { name: "Desk, 192.0.2.21" })).toBeTruthy()
    const dns = await screen.findByRole("link", { name: "printer.lan, 192.0.2.22" })
    expect(dns.getAttribute("href")).toBe("/hosts/192.0.2.22")
  })

  it("leads with the address when the name is only the Device's vendor, then the bare address", async () => {
    serve({
      hosts: {
        "192.0.2.23": { status: "none", device: { mac, vendor: "Acme" } },
        "192.0.2.24": { status: "none" },
      },
    })
    renderWith(
      <>
        <NamedHost address="192.0.2.23" />
        <NamedHost address="192.0.2.24" />
      </>,
    )
    const guess = await screen.findByRole("link", { name: "192.0.2.23, Acme device" })
    expect(guess.firstElementChild!.textContent).toBe("192.0.2.23")
    const bare = await screen.findByRole("link", { name: "192.0.2.24" })
    expect(bare.getAttribute("href")).toBe("/hosts/192.0.2.24")
    expect(screen.queryByText("Resolving")).toBeNull()
  })

  it("asks for every address on screen in one request", async () => {
    serve({ hosts: { "192.0.2.30": { name: "a.lan", source: "dns", status: "resolved" } } })
    const addresses = Array.from({ length: 12 }, (_, i) => `192.0.2.${30 + i}`)
    renderWith(
      <>
        {addresses.map((a) => (
          <NamedHost key={a} address={a} />
        ))}
        <NamedHost address="192.0.2.30" tight />
      </>,
    )
    await screen.findAllByRole("link", { name: "a.lan, 192.0.2.30" })
    const asked = calls("/api/host-names")
    expect(asked).toHaveLength(1)
    expect(new URL(asked[0], "http://x").searchParams.getAll("host").sort()).toEqual([...addresses].sort())
  })

  it("keeps the address in the tooltip when tight", async () => {
    serve({ hosts: { "192.0.2.40": { name: "nas.lan", source: "dns", status: "resolved" } } })
    renderWith(<NamedHost address="192.0.2.40" tight />)
    const link = await screen.findByRole("link", { name: "nas.lan, 192.0.2.40" })
    expect(link.textContent).toBe("nas.lan")
    expect(link.hasAttribute("title")).toBe(false)
    await userEvent.tab()
    expect(link).toBe(document.activeElement)
    expect((await screen.findByRole("tooltip")).textContent).toContain("192.0.2.40")
  })

  it("leads with the address on one line too when the name is only a vendor's guess", async () => {
    serve({ hosts: { "192.0.2.43": { status: "none", device: { mac, vendor: "Acme" } } } })
    renderWith(
      <>
        <NamedHost address="192.0.2.43" tight />
        <LocalHostName address="192.0.2.43" />
      </>,
    )
    const link = await screen.findByRole("link", { name: "192.0.2.43, Acme device" })
    expect(link.textContent).toBe("192.0.2.43 Acme device")
    await waitFor(() => expect(screen.getAllByText("192.0.2.43")).toHaveLength(2))
    expect(screen.getAllByText("Acme device")).toHaveLength(2)
  })

  it("shows the address with each of two names that read the same, wherever they are on screen", async () => {
    serve({
      hosts: {
        "192.0.2.44": { name: "iPhone", source: "dns", status: "resolved" },
        "192.0.2.45": { name: "iPhone", source: "dns", status: "resolved" },
        "192.0.2.46": { name: "nas.lan", source: "dns", status: "resolved" },
      },
    })
    const { rerender } = renderWith(
      <>
        <NamedHost address="192.0.2.44" tight />
        <LocalHostName address="192.0.2.45" />
        <NamedHost address="192.0.2.46" tight />
      </>,
    )
    const first = await screen.findByRole("link", { name: "iPhone, 192.0.2.44" })
    await waitFor(() => expect(first.textContent).toBe("iPhone 192.0.2.44"))
    expect(screen.getByText("192.0.2.45")).toBeTruthy()
    expect(screen.getByRole("link", { name: "nas.lan, 192.0.2.46" }).textContent).toBe("nas.lan")

    // Alone on screen again, the name needs no address.
    rerender(
      <QueryClientProvider client={client!}>
        <MemoryRouter>
          <NamedHost address="192.0.2.44" tight />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    await waitFor(() => expect(screen.getByRole("link", { name: "iPhone, 192.0.2.44" }).textContent).toBe("iPhone"))
  })

  it("leaves the Device out when asked to, so a Device's own page doesn't link to itself", async () => {
    serve({ hosts: { "192.0.2.41": { name: "nas.lan", source: "dns", status: "resolved", device: { mac, vendor: "Acme" } } }, labels: { [mac]: "Mail server" } })
    renderWith(<NamedHost address="192.0.2.41" device={null} />)
    const link = await screen.findByRole("link", { name: "nas.lan, 192.0.2.41" })
    expect(link.getAttribute("href")).toBe("/hosts/192.0.2.41")
  })

  it("drops a Device name that was cleared once the labels have loaded", async () => {
    serve({ hosts: { "192.0.2.42": { name: "nas.lan", source: "dns", status: "resolved", device: { mac, label: "Stale name" } } }, labels: {} })
    renderWith(<NamedHost address="192.0.2.42" />)
    expect(await screen.findByRole("link", { name: "nas.lan, 192.0.2.42" })).toBeTruthy()
    expect(screen.queryByText("Stale name")).toBeNull()
  })
})

describe("a link to another detail page", () => {
  const at = "/remote/203.0.113.5?tab=talked-to&by=service&range=6h"

  it("carries the time range, not the page's own tab or grouping", () => {
    serve({})
    renderWith(
      <>
        <NamedHost address="192.0.2.20" />
        <NamedRemote address="198.51.100.1" />
      </>,
      at,
    )
    expect(screen.getByRole("link", { name: /192\.0\.2\.20/ }).getAttribute("href")).toBe("/hosts/192.0.2.20?range=6h")
    expect(screen.getByRole("link", { name: /198\.51\.100\.1/ }).getAttribute("href")).toBe("/remote/198.51.100.1?range=6h")
  })

  it("has no query at all when the page had only its tab", () => {
    serve({})
    renderWith(<NamedHost address="192.0.2.20" />, "/remote/203.0.113.5?tab=talked-to")
    expect(screen.getByRole("link", { name: /192\.0\.2\.20/ }).getAttribute("href")).toBe("/hosts/192.0.2.20")
  })
})

describe("NamedRemote", () => {
  it("names a Remote IP by reverse DNS before the name it was looked up as", async () => {
    serve({ remotes: { "198.51.100.1": { name: "edge-1.cdn.example", status: "resolved" }, "198.51.100.2": { status: "none" } } })
    renderWith(
      <>
        <NamedRemote address="198.51.100.1" answer="video.example" />
        <NamedRemote address="198.51.100.2" answer="video.example" />
      </>,
    )
    const rdns = await screen.findByRole("link", { name: "edge-1.cdn.example, 198.51.100.1" })
    expect(rdns.getAttribute("href")).toBe("/remote/198.51.100.1")
    expect(screen.getByTitle("Looked up as video.example")).toBeTruthy()
    expect(await screen.findByRole("link", { name: "video.example, 198.51.100.2" })).toBeTruthy()
    expect(calls("/api/reverse-dns")).toHaveLength(1)
  })
})

describe("NamedExporter", () => {
  it("shows the name with the address in the tooltip, linking to its page", async () => {
    renderWith(<NamedExporter address="192.0.2.1" />)
    const link = screen.getByRole("link", { name: "edge-router, 192.0.2.1" })
    expect(link.textContent).toBe("edge-router")
    expect(link.hasAttribute("title")).toBe(false)
    expect(link.getAttribute("href")).toBe("/sources/exporters/192.0.2.1")
    await userEvent.tab()
    expect((await screen.findByRole("tooltip")).textContent).toBe("192.0.2.1")
  })

  it("shows the address of one without a name", () => {
    renderWith(<NamedExporter address="192.0.2.2" />)
    expect(screen.getByRole("link", { name: "192.0.2.2" })).toBeTruthy()
  })
})

describe("NamedSource", () => {
  it("shows the name and kind, linking to its Sources row", () => {
    const { container } = renderWith(<NamedSource id={syslog.id} />)
    const link = screen.getByRole("link", { name: "Network devices (Syslog)" })
    expect(link.getAttribute("href")).toBe(`/sources?syslog=${syslog.id}#kind-syslog`)
    expectNoInternalIds(container, [syslog.id])
  })

  it("calls a source that was deleted a deleted source, never by its ID", () => {
    const { container } = renderWith(
      <>
        <NamedSource id="5e1a3d1cc7027547" />
        <NamedSource id="flowmon" />
      </>,
    )
    expect(screen.getByText("deleted source")).toBeTruthy()
    expect(screen.getByRole("link", { name: "Flowmon (internal)" }).getAttribute("href")).toBe("/settings/diagnostics")
    expectNoInternalIds(container, ["5e1a3d1cc7027547"])
  })

  it("numbers the deleted sources of one list", () => {
    const among = ["5e1a3d1cc7027547", "00ff00ff00ff00ff", syslog.id]
    const { container } = renderWith(
      <>
        {among.map((id) => (
          <NamedSource key={id} id={id} among={among} />
        ))}
      </>,
    )
    expect(screen.getByText("deleted source 1")).toBeTruthy()
    expect(screen.getByText("deleted source 2")).toBeTruthy()
    expectNoInternalIds(container, among.slice(0, 2))
  })

  it("shows the loading placeholder, not a name, while the sources list loads", () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    fetchMock.mockImplementation(() => new Promise(() => {}))
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <NamedSource id="5e1a3d1cc7027547" />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(screen.getByText("Loading")).toBeTruthy()
    expect(screen.queryByText("deleted source")).toBeNull()
  })
})

describe("the links of names", () => {
  it("keep the time range and Exporter, and leave the page's own filters", async () => {
    serve({})
    const { container } = renderWith(
      <>
        <NamedHost address="192.0.2.20" />
        <NamedRemote address="203.0.113.5" />
        <NamedExporter address="192.0.2.1" />
        <NamedSource id={syslog.id} />
      </>,
      `/flows?${sharedQuery}&${strayQuery}`,
    )
    expect(await screen.findByRole("link", { name: /Network devices/ })).toBeTruthy()
    expect(expectLinksCarryOnlyShared(container)).toContain(`/sources/exporters/192.0.2.1?${sharedQuery}`)
    expect(screen.getByRole("link", { name: /Network devices/ }).getAttribute("href")).toBe(`/sources?${sharedQuery}&syslog=${syslog.id}#kind-syslog`)
  })
})
