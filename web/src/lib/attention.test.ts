import { describe, expect, it } from "vitest"

import type { DataSource, ExporterStatus, InterfacesResponse } from "@/lib/api"
import { attentionItems, ofKind } from "./attention"

const exporter = (address: string, over: Partial<ExporterStatus> = {}) =>
  ({
    address,
    approval: "approved",
    name: "",
    role: "edge",
    classificationMode: "interface",
    pendingDroppedRecords: 0,
    ...over,
  }) as ExporterStatus

const source = (id: string, state: DataSource["health"]["state"], error?: string) =>
  ({ id, kind: "syslog", name: `Source ${id}`, health: { state, error } }) as DataSource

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
        href: "/sources#exporter-198.51.100.1",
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
    expect(item).toMatchObject({ kind: "source-failing", subject: "Source s1", href: "/sources?syslog=s1#kind-syslog", error: "refused" })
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
})
