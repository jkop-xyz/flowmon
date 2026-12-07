import { describe, expect, it } from "vitest"

import { actionLabel, auditQuery, emptyAuditFilters, targetLink } from "@/lib/audit"

describe("auditQuery", () => {
  const now = Date.parse("2026-12-07T12:00:00Z")

  it("counts a range back from now and drops empty fields", () => {
    const q = auditQuery({ ...emptyAuditFilters, user: " pat ", range: "7d" }, now)
    expect(q.get("user")).toBe("pat")
    expect(q.get("from")).toBe("2026-11-30T12:00:00Z")
    expect(q.has("action")).toBe(false)
    expect(q.has("target")).toBe(false)
  })

  it("sends no lower bound for all time", () => {
    expect(auditQuery({ ...emptyAuditFilters, range: "all" }, now).has("from")).toBe(false)
  })
})

describe("actionLabel", () => {
  it("puts the verb first and the permission after it", () => {
    expect(actionLabel("exporters:write approve")).toBe("approve · exporters:write")
    expect(actionLabel("auth login")).toBe("auth login")
  })
})

describe("targetLink", () => {
  it("links targets that have a page", () => {
    expect(targetLink({ targetKind: "devices", target: "aa:bb:cc:dd:ee:ff" })).toBe("/devices/aa%3Abb%3Acc%3Add%3Aee%3Aff")
    expect(targetLink({ targetKind: "users", target: "pat" })).toBe("/settings/users")
    expect(targetLink({ targetKind: "sources", target: "x" })).toBeUndefined()
    expect(targetLink({ targetKind: "devices" })).toBeUndefined()
  })
})
