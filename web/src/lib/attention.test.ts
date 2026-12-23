import { describe, expect, it } from "vitest"

import {
  ApiError,
  NetworkError,
  type Channel,
  type DataSource,
  type DeviceSoftware,
  type ExporterStatus,
  type InterfacesResponse,
  type NotificationEvent,
  type RouterOSOverview,
  type SecurityNotice,
} from "@/lib/api"
import { digestOf } from "@/test/event-digest"
import { attentionItems as items, mikrotikNotices, ofKind, readChecks, setupDone, setupSteps, type AttentionInputs } from "./attention"

const now = Date.parse("2026-12-16T12:00:00Z")
const attentionItems = (inputs: Omit<AttentionInputs, "now"> & { now?: number }) => items({ now, ...inputs })

const exporter = (address: string, over: Partial<ExporterStatus> = {}) =>
  ({
    address,
    approval: "approved",
    name: "",
    role: "edge",
    classificationMode: "interface",
    pendingDroppedRecords: 0,
    seen: true,
    lastSeen: new Date(now - 10_000).toISOString(),
    ...over,
  }) as ExporterStatus

const source = (id: string, state: DataSource["health"]["state"], error?: string) =>
  ({ id, kind: "syslog", name: `Source ${id}`, health: { state, diagnosis: error ? { code: "unknown", raw: error } : undefined } }) as DataSource

const interfaces = (...roles: string[]) =>
  ({
    hasInterfaceNumbers: true,
    interfaces: roles.map((role, i) => ({ index: i + 1, name: `if${i}`, role })),
  }) as unknown as InterfacesResponse

describe("attentionItems", () => {
  it("is empty when all is well", () => {
    const items = attentionItems({
      exporters: [exporter("198.51.100.1")],
      sources: [source("a", "ok"), source("b", "starting"), source("c", "disabled")],
      interfaces: { "198.51.100.1": interfaces("wan", "") },
    })
    expect(items).toEqual([])
  })

  it("flags a waiting Exporter with what it drops, named by its address until it has a name", () => {
    const items = attentionItems({
      exporters: [exporter("198.51.100.1", { approval: "pending", classificationMode: "", pendingDroppedRecords: 42 })],
      sources: [],
      interfaces: {},
    })
    expect(items).toEqual([
      {
        kind: "exporter-waiting",
        subject: "198.51.100.1",
        href: "/sources/exporters/198.51.100.1",
        address: "198.51.100.1",
        droppedRecords: 42,
      },
    ])
  })

  it("flags an approved Exporter sorting by Interface with none marked WAN", () => {
    const items = attentionItems({
      exporters: [exporter("198.51.100.1", { name: "edge-router" })],
      sources: [],
      interfaces: { "198.51.100.1": interfaces("lan", "") },
    })
    expect(items.map((i) => [i.kind, i.subject])).toEqual([["exporter-no-wan", "edge-router"]])
  })

  it("leaves out Exporters that don't need a WAN Interface, or whose Interfaces aren't known", () => {
    const items = attentionItems({
      exporters: [
        exporter("198.51.100.1", { classificationMode: "address" }),
        exporter("198.51.100.2", { role: "internal" }),
        exporter("198.51.100.3"),
        exporter("198.51.100.4"),
        exporter("198.51.100.5", { approval: "ignored" }),
      ],
      sources: [],
      interfaces: {
        "198.51.100.1": interfaces("lan"),
        "198.51.100.2": interfaces("lan"),
        "198.51.100.4": { hasInterfaceNumbers: false, interfaces: [] } as unknown as InterfacesResponse,
        "198.51.100.5": interfaces("lan"),
      },
    })
    expect(items).toEqual([])
  })

  it("flags a failing Data Source with a link to it", () => {
    const [item] = attentionItems({ exporters: [], sources: [source("s1", "failing", "refused")], interfaces: {} })
    expect(item).toMatchObject({ kind: "source-failing", subject: "Source s1", href: "/sources?syslog=s1#kind-syslog", diagnosis: { code: "unknown", raw: "refused" } })
  })

  it("orders by urgency: Flows dropped, then misclassified, then a failing source", () => {
    const items = attentionItems({
      exporters: [exporter("198.51.100.1"), exporter("198.51.100.2", { approval: "pending" })],
      sources: [source("s1", "failing")],
      interfaces: { "198.51.100.1": interfaces("lan") },
    })
    expect(items.map((i) => i.kind)).toEqual(["exporter-waiting", "exporter-no-wan", "source-failing"])
    expect(ofKind(items, "exporter-no-wan").map((i) => i.address)).toEqual(["198.51.100.1"])
  })

  it("doesn't know the WAN of an Exporter whose Interfaces haven't loaded, and says so through the checks", () => {
    const inputs = { exporters: [exporter("198.51.100.1")], sources: [], interfaces: {} }
    expect(attentionItems(inputs)).toEqual([])
    const pending = { isPending: true, isError: false, error: null }
    expect(readChecks([{ what: "the Interfaces of 198.51.100.1", href: "/sources", query: pending }]).ready).toBe(false)
  })

  it("names a lookup that failed, with the reason, as a row", () => {
    const checks = readChecks([
      { what: "the Exporters", href: "/sources", query: { isPending: false, isError: false, error: null } },
      { what: "the Interfaces of edge-router", href: "/sources/exporters/1", query: { isPending: false, isError: true, error: new Error("502 bad gateway") } },
    ])
    expect(checks.ready).toBe(true)
    const [item] = attentionItems({ exporters: [], sources: [], interfaces: {}, unchecked: checks.unchecked })
    expect(item).toMatchObject({ kind: "check-failed", subject: "the Interfaces of edge-router", error: "502 bad gateway" })
  })

  it("leaves a lookup that failed because Flowmon can't be reached to the connection banner", () => {
    const failed = (error: unknown) => ({ isPending: false, isError: true, error })
    const checks = readChecks([
      { what: "the Exporters", href: "/sources", query: failed(new NetworkError(new TypeError("Failed to fetch"))) },
      { what: "the Data Sources", href: "/sources", query: failed(new ApiError(504, "504 Gateway Timeout")) },
      { what: "the Events of the last day", href: "/activity", query: failed(new ApiError(500, "disk full", true)) },
    ])
    expect(checks.unchecked.map((u) => u.what)).toEqual(["the Events of the last day"])
  })

  it("flags Flows that stopped, and a silent or never-seen approved Exporter", () => {
    const quiet = { approvedExporters: 1, quiet: true, warnAfterSeconds: 300, lastFlow: "2026-12-16T11:00:00Z", lastFlowFrom: "198.51.100.1" }
    expect(attentionItems({ exporters: [exporter("198.51.100.1")], sources: [], interfaces: { "198.51.100.1": interfaces("wan") }, collection: quiet }).map((i) => i.kind)).toEqual([
      "flows-stopped",
    ])
  })

  describe("a silent Exporter", () => {
    const at = (minutesAgo: number) => new Date(now - minutesAgo * 60_000).toISOString()
    const fine = exporter("198.51.100.1", { classificationMode: "address" })
    const silent = exporter("198.51.100.2", { lastSeen: at(10), classificationMode: "address" })
    const never = exporter("198.51.100.3", { seen: false, lastSeen: "", classificationMode: "address" })
    const rows = (warnAfterSeconds?: number, started = at(600)) =>
      attentionItems({
        exporters: [fine, silent, never],
        sources: [],
        interfaces: {},
        started,
        collection: warnAfterSeconds === undefined ? undefined : { approvedExporters: 3, quiet: false, warnAfterSeconds },
      }).map((i) => [i.kind, i.subject])

    it("is one that sent nothing for as long as the setting says, or hasn't since Flowmon started", () => {
      expect(rows(300)).toEqual([
        ["exporter-silent", "198.51.100.2"],
        ["exporter-silent", "198.51.100.3"],
      ])
      expect(rows(3600)).toEqual([["exporter-silent", "198.51.100.3"]])
    })

    it("has that long to be heard from after Flowmon started", () => {
      expect(rows(3600, at(2))).toEqual([])
    })

    it("isn't a row with the warning off, or before the setting is read", () => {
      expect(rows(0)).toEqual([])
      expect(rows()).toEqual([])
    })
  })

  describe("RouterOS", () => {
    const device = (name: string, over: Partial<DeviceSoftware> = {}): DeviceSoftware => ({
      source: name,
      name,
      version: "7.12.1",
      released: "2023-11-17T00:00:00Z",
      seen: "2026-12-16T11:59:00Z",
      channel: "stable",
      latest: { version: "7.16.2", released: "2024-11-26T00:00:00Z", changelog: "https://mikrotik.com/download/changelogs?7.16.2" },
      updateAvailable: true,
      ...over,
    })
    const notice = (title: string, published: string): SecurityNotice => ({ title, link: `https://mikrotik.com/supportsec/${title}`, published, summary: "" })
    const routerOS = (...devices: DeviceSoftware[]) => ({
      devices,
      notices: [notice("winbox", "2024-03-01T00:00:00Z"), notice("old", "2023-01-01T00:00:00Z")],
    })
    const rows = (routeros: RouterOSOverview) => attentionItems({ exporters: [], sources: [], interfaces: {}, routeros })

    it("flags a security notice published after the installed RouterOS came out, linking to it", () => {
      const [item, update] = rows(routerOS(device("edge-router")))
      expect(item).toMatchObject({ kind: "routeros-notice", subject: "edge-router", version: "7.12.1", href: "https://mikrotik.com/supportsec/winbox" })
      expect(ofKind([item], "routeros-notice")[0].notices.map((n) => n.title)).toEqual(["winbox"])
      expect(update).toMatchObject({ kind: "routeros-update", subject: "edge-router", latest: "7.16.2", href: "https://mikrotik.com/download/changelogs?7.16.2" })
    })

    it("names every device of one version in one row, and links to MikroTik's list for several notices", () => {
      const data = routerOS(device("edge-router"), device("garage-ap"), device("lab", { version: "7.16.2", released: "2024-11-26T00:00:00Z", updateAvailable: false }))
      data.notices.unshift(notice("dns", "2024-12-01T00:00:00Z"))
      expect(rows(data).map((i) => [i.kind, i.subject, i.href])).toEqual([
        ["routeros-notice", "edge-router and garage-ap", mikrotikNotices],
        ["routeros-notice", "lab", "https://mikrotik.com/supportsec/dns"],
        ["routeros-update", "edge-router and garage-ap", "https://mikrotik.com/download/changelogs?7.16.2"],
      ])
    })

    it("says nothing for an up-to-date device with no newer notice, or one whose release date is unknown", () => {
      const current = device("edge-router", { version: "7.16.2", released: "2024-11-26T00:00:00Z", updateAvailable: false })
      const unknown = device("garage-ap", { released: undefined, latest: undefined, updateAvailable: false })
      expect(rows(routerOS(current, unknown))).toEqual([])
    })
  })
})

const channel = (over: Partial<Channel> = {}) => ({ id: "c1", name: "Ops", enabled: true, ...over }) as Channel
const delivery = (state: "sent" | "failed", time: string): NotificationEvent =>
  ({ id: time, time, deliveries: [{ channel: "c1", state, error: state === "failed" ? "refused" : "" }] }) as unknown as NotificationEvent
const failing = (channels: Channel[], events: NotificationEvent[]) =>
  ofKind(attentionItems({ exporters: [], sources: [], interfaces: {}, channels, digest: digestOf(events) }), "channel-failing")

describe("a failing Channel", () => {
  const failedTest = { at: "2026-12-16T10:00:00Z", ok: false as const, diagnosis: { code: "unknown" as const, raw: "403" } }

  it("is failing when its test failed and nothing was delivered since", () => {
    expect(failing([channel({ lastTest: failedTest })], [delivery("sent", "2026-12-16T09:00:00Z")]).map((i) => i.diagnosis?.raw)).toEqual(["403"])
  })

  it("is fine when a message was delivered after the test failed", () => {
    expect(failing([channel({ lastTest: failedTest })], [delivery("sent", "2026-12-16T11:00:00Z")])).toEqual([])
  })

  it("is failing when a message failed after a test that passed", () => {
    const passed = { at: "2026-12-16T10:00:00Z", ok: true as const, message: "ok" }
    expect(failing([channel({ lastTest: passed })], [delivery("failed", "2026-12-16T11:00:00Z")]).map((i) => i.diagnosis?.raw)).toEqual(["refused"])
  })

  it("shows a viewer that it fails, without a reason, and lets a later delivery clear it", () => {
    const viewers = channel({ failing: true, testedAt: failedTest.at })
    expect(failing([viewers], [])).toMatchObject([{ kind: "channel-failing", subject: "Ops", diagnosis: undefined }])
    expect(failing([viewers], [delivery("sent", "2026-12-16T11:00:00Z")])).toEqual([])
    expect(failing([channel({ failing: true })], [delivery("sent", "2026-12-16T11:00:00Z")])).toHaveLength(1)
  })
})

describe("repeated Events", () => {
  it("counts every Event of the day the server counted, past the 200 one page of the log holds", () => {
    const run = { rule: "dns", ruleName: "DNS bypass", kind: "bypass", kindLabel: "DNS bypasses AdGuard Home", subject: "phone" }
    const digest = {
      events: 260,
      runs: [
        { ...run, title: "Phone bypasses AdGuard Home", count: 250, newest: "2026-12-16T11:59:00Z", addresses: 3, problem: false },
        { ...run, subject: "tv", title: "TV bypasses AdGuard Home", count: 2, newest: "2026-12-16T11:00:00Z", addresses: 1, problem: false },
      ],
      channels: [],
    }
    expect(ofKind(attentionItems({ exporters: [], sources: [], interfaces: {}, digest }), "events-repeated")).toMatchObject([
      { subject: "Phone bypassed AdGuard Home 250× to 3 addresses", count: 250 },
    ])
  })
})

describe("Getting started", () => {
  const steps = (exporters: ExporterStatus[]) => setupSteps({ exporters, sources: [], channels: [], listeners: [] })

  it("is over once a router is approved, with or without a WAN Interface", () => {
    expect(setupDone(steps([exporter("198.51.100.1")]))).toBe(true)
    expect(setupDone(steps([exporter("198.51.100.1", { approval: "pending" })]))).toBe(false)
    expect(setupDone(steps([]))).toBe(false)
  })
})
