import { describe, expect, it } from "vitest"

import { windowPivots } from "./window-pivots"

const from = new Date("2026-12-17T17:05:00Z")
const to = new Date("2026-12-17T17:12:00Z")
const window = { from: "2026-12-17T17:05:00Z", to: "2026-12-17T17:12:00Z" }
const params = (to: { search: string }) => Object.fromEntries(new URLSearchParams(to.search))

describe("windowPivots", () => {
  it("carries the window to Flows, Logs and DNS for the whole network", () => {
    const p = windowPivots({ kind: "all" }, from, to, "?range=1h&exporter=10.0.0.1", "/")
    expect(p.flows.pathname).toBe("/flows")
    expect(params(p.flows)).toEqual({ ...window, exporter: "10.0.0.1" })
    expect(p.logs?.pathname).toBe("/logs")
    expect(params(p.logs!)).toEqual({ ...window, exporter: "10.0.0.1" })
    expect(p.dns?.pathname).toBe("/dns")
    expect(params(p.dns!)).toEqual({ ...window, exporter: "10.0.0.1" })
  })

  it("has no DNS pivot on a DNS page, and no Logs pivot on the Logs page", () => {
    expect(windowPivots({ kind: "all" }, from, to, "", "/dns").dns).toBeUndefined()
    const logs = windowPivots({ kind: "network" }, from, to, "?q=error", "/logs")
    expect(logs.logs).toBeUndefined()
    expect(logs.dns).toBeDefined()
  })

  it("filters by a Remote IP: Flows by remote, Logs by the lines that name it, and no DNS", () => {
    const p = windowPivots(
      { kind: "address", address: "203.0.113.5", local: false },
      from,
      to,
      "",
      "/remote/203.0.113.5",
    )
    expect(params(p.flows)).toEqual({ ...window, remote: "203.0.113.5" })
    expect(params(p.logs!)).toEqual({ ...window, mention: "203.0.113.5" })
    expect(p.dns).toBeUndefined()
  })

  it("filters by a Local Host's address, and opens its DNS tab", () => {
    const p = windowPivots({ kind: "address", address: "192.168.88.44", local: true }, from, to, "", "/logs")
    expect(params(p.flows)).toEqual({ ...window, host: "192.168.88.44" })
    expect(p.logs).toBeUndefined()
    expect(p.dns?.pathname).toBe("/hosts/192.168.88.44")
    expect(params(p.dns!)).toEqual({ ...window, tab: "dns" })
  })

  it("filters a device that sends Flows and logs by its Exporter and its address", () => {
    const p = windowPivots(
      { kind: "exporter", exporter: "10.0.0.1", address: "10.0.0.1" },
      from,
      to,
      "?tab=health",
      "/snmp/router",
    )
    expect(params(p.flows)).toEqual({ ...window, exporter: "10.0.0.1" })
    expect(params(p.logs!)).toEqual({ ...window, address: "10.0.0.1" })
    expect(p.dns).toBeUndefined()
    // A device with no Exporter: Flows carry only the window.
    expect(params(windowPivots({ kind: "exporter", address: "10.0.0.9" }, from, to, "", "/").flows)).toEqual(window)
  })

  it("filters by a Local Host, and opens its own DNS tab", () => {
    const p = windowPivots(
      { kind: "host", host: "192.168.88.44" },
      from,
      to,
      "?tab=activity&by=service",
      "/hosts/192.168.88.44",
    )
    expect(params(p.flows)).toEqual({ ...window, host: "192.168.88.44" })
    expect(params(p.logs!)).toEqual({ ...window, address: "192.168.88.44" })
    expect(p.dns?.pathname).toBe("/hosts/192.168.88.44")
    expect(params(p.dns!)).toEqual({ ...window, tab: "dns" })
  })

  it("filters by a Device", () => {
    const p = windowPivots(
      { kind: "host", host: "device:aa:bb:cc:dd:ee:ff" },
      from,
      to,
      "?tab=talked-to",
      "/devices/aa:bb:cc:dd:ee:ff",
    )
    expect(params(p.flows)).toEqual({ ...window, device: "aa:bb:cc:dd:ee:ff" })
    expect(params(p.logs!)).toEqual({ ...window, device: "aa:bb:cc:dd:ee:ff" })
    expect(p.dns?.pathname).toBe("/devices/aa%3Abb%3Acc%3Add%3Aee%3Aff")
  })

  it("filters by a domain, and has no DNS pivot to itself", () => {
    const p = windowPivots({ kind: "domain", domain: "example.com" }, from, to, "?tab=names", "/dns/example.com")
    expect(params(p.flows)).toEqual({ ...window, domain: "example.com" })
    expect(params(p.logs!)).toEqual({ ...window, q: "example.com" })
    expect(p.dns).toBeUndefined()
  })

  it("drops the page's tab and grouping but not the Exporter", () => {
    const p = windowPivots({ kind: "all" }, from, to, "?tab=talked-to&by=service&exporter=x", "/")
    expect(params(p.flows)).toEqual({ ...window, exporter: "x" })
  })
})
