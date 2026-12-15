import { describe, expect, it } from "vitest"

import { hashTargets, rowOpen } from "./rows"

describe("rowOpen", () => {
  it("is closed with nothing to look at", () => {
    expect(rowOpen(null, false, false)).toBe(false)
  })
  it("opens by itself for attention or a pointer", () => {
    expect(rowOpen(null, true, false)).toBe(true)
    expect(rowOpen(null, false, true)).toBe(true)
  })
  it("lets a choice made by hand win over both", () => {
    expect(rowOpen(false, true, true)).toBe(false)
    expect(rowOpen(true, false, false)).toBe(true)
  })
})

describe("hashTargets", () => {
  it("matches the row's own id", () => {
    expect(hashTargets("#kind-syslog", "kind-syslog")).toBe(true)
    expect(hashTargets("#kind-syslog", "kind-snmp")).toBe(false)
    expect(hashTargets("", "kind-syslog")).toBe(false)
  })
  it("reads an encoded hash", () => {
    expect(hashTargets("#exporter-2001%3Adb8%3A%3A1", "exporter-2001:db8::1")).toBe(true)
    expect(hashTargets("#%E0%A4%A", "x")).toBe(false)
  })
  it("matches what a row holds", () => {
    const holds = (hash: string) => hash.startsWith("#exporter-")
    expect(hashTargets("#exporter-192.0.2.1", "exporters", holds)).toBe(true)
    expect(hashTargets("#kind-snmp", "exporters", holds)).toBe(false)
  })
})
