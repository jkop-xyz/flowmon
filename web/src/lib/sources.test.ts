import { describe, expect, it } from "vitest"

import type { DataSource, ExporterStatus, SourceKind } from "./api"
import {
  exportersSummary,
  kindSubtitle,
  kindSummary,
  sections,
  sourceEndpoint,
  sourceNote,
  sourceTotals,
} from "./sources"

const NOW = Date.parse("2026-12-15T12:00:00Z")
const ago = (seconds: number) => new Date(NOW - seconds * 1000).toISOString()

function source(state: DataSource["health"]["state"], extra: Partial<DataSource> = {}): DataSource {
  return {
    id: "s1",
    kind: "syslog",
    name: "Routers",
    enabled: true,
    settings: {},
    created: ago(9999),
    secretsSet: [],
    locked: false,
    health: { state, since: ago(600) },
    ...extra,
  }
}

function exporter(approval: ExporterStatus["approval"], lastSeenAgo = 5): ExporterStatus {
  return { address: "192.0.2.1", approval, lastSeen: ago(lastSeenAgo) } as ExporterStatus
}

describe("kindSummary", () => {
  it("says None yet without sources", () => {
    expect(kindSummary([])).toEqual({ text: "None yet", tone: "idle" })
  })
  it("counts what is healthy", () => {
    expect(kindSummary([source("ok"), source("ok")])).toEqual({ text: "2 healthy", tone: "ok" })
  })
  it("puts failing first, in the failing tone", () => {
    expect(kindSummary([source("ok"), source("failing")])).toEqual({
      text: "1 failing · 1 healthy",
      tone: "failing",
    })
  })
  it("names the other states", () => {
    expect(kindSummary([source("starting"), source("disabled")])).toEqual({ text: "1 waiting · 1 off", tone: "idle" })
  })
})

describe("exportersSummary", () => {
  it("is idle without Exporters", () => {
    expect(exportersSummary([], NOW)).toEqual({ text: "None yet", tone: "idle" })
  })
  it("is ok for an approved Exporter that is sending", () => {
    expect(exportersSummary([exporter("approved")], NOW)).toEqual({ text: "1 approved", tone: "ok" })
  })
  it("is idle for an approved Exporter gone quiet", () => {
    expect(exportersSummary([exporter("approved", 600)], NOW).tone).toBe("idle")
  })
  it("asks for a look while one waits for approval", () => {
    expect(exportersSummary([exporter("approved"), exporter("pending")], NOW)).toEqual({
      text: "1 approved · 1 waiting for approval",
      tone: "warning",
    })
  })
})

describe("sourceTotals", () => {
  it("counts approved Exporters and Data Sources apart", () => {
    const sources = [source("ok"), source("failing"), source("starting")]
    const exporters = [exporter("approved"), exporter("approved", 600), exporter("pending"), exporter("ignored")]
    expect(sourceTotals(sources, exporters)).toEqual({ exporters: 2, dataSources: 3 })
  })
})

describe("sourceNote", () => {
  it("says how long ago a healthy source got something", () => {
    const s = source("ok", { health: { state: "ok", since: ago(900), lastSuccess: ago(0), detail: "20 new" } })
    expect(sourceNote(s, NOW)).toEqual({ status: "healthy", detail: "now · 20 new" })
  })
  it("says how long a failing source has been quiet", () => {
    const s = source("failing", { health: { state: "failing", since: ago(3000), lastSuccess: ago(42 * 60 + 18) } })
    expect(sourceNote(s, NOW)).toEqual({ status: "failing", detail: "No lines for 42 min" })
  })
  it("counts whole hours once the quiet spell passes two", () => {
    const s = source("failing", { health: { state: "failing", since: ago(9000), lastSuccess: ago(3 * 3600 + 1500) } })
    expect(sourceNote(s, NOW).detail).toBe("No lines for 3 h")
  })
  it("still reads when nothing ever arrived", () => {
    expect(sourceNote(source("failing"), NOW)).toEqual({ status: "failing", detail: undefined })
    expect(sourceNote(source("disabled"), NOW)).toEqual({ status: "off" })
    expect(sourceNote(source("starting"), NOW)).toEqual({ status: "waiting" })
  })
})

describe("sourceEndpoint", () => {
  const syslog = {
    name: "syslog",
    fields: [
      { key: "udp", default: "true" },
      { key: "udp_port", default: "514" },
      { key: "tcp", default: "true" },
      { key: "tcp_port", default: "514" },
      { key: "tls", default: "false" },
      { key: "tls_port", default: "6514" },
    ],
  } as SourceKind
  it("prefers an address", () => {
    expect(sourceEndpoint(source("ok", { kind: "adguard", settings: { url: "http://192.168.88.2:3000" } }))).toBe(
      "http://192.168.88.2:3000",
    )
  })
  it("lists the ports a Syslog source listens on", () => {
    expect(sourceEndpoint(source("ok"), syslog)).toBe("UDP 514 · TCP 514")
    expect(sourceEndpoint(source("ok", { settings: { udp: "false", tls: "true" } }), syslog)).toBe("TCP 514 · TLS 6514")
  })
})

describe("sections", () => {
  const kind = (name: string, category: SourceKind["category"]) => ({ name, category }) as SourceKind
  it("orders the headings and drops the empty ones, keeping Flows", () => {
    const kinds = [kind("syslog", "logs"), kind("snmp", "enrichment"), kind("adguard", "enrichment")]
    expect(sections(kinds).map((s) => [s.title, s.kinds.map((k) => k.name)])).toEqual([
      ["Flows", []],
      ["DNS", ["adguard"]],
      ["Network", ["snmp"]],
      ["Logs", ["syslog"]],
    ])
    expect(sections([]).map((s) => s.title)).toEqual(["Flows"])
  })
})

describe("kindSubtitle", () => {
  it("falls back to the first sentence of the description", () => {
    expect(kindSubtitle({ name: "new", description: "Reads things. Then more." } as SourceKind)).toBe("Reads things.")
  })
})
