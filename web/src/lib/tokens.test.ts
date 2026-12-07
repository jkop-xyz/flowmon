import { describe, expect, it } from "vitest"

import type { Permission } from "@/lib/auth"
import { isExpired, permissionSummary, presets, type ApiToken } from "@/lib/tokens"

const operator: Permission[] = ["read", "preferences:write", "labels:write"]

describe("presets", () => {
  it("Read only keeps just read, and nothing for a user who can't read", () => {
    const readOnly = presets.find((p) => p.label === "Read only")!
    expect(readOnly.pick(operator)).toEqual(["read"])
    expect(readOnly.pick(["backup"])).toEqual([])
  })

  it("Same as my role is a copy of what the user holds", () => {
    const same = presets.find((p) => p.label === "Same as my role")!
    const picked = same.pick(operator)
    expect(picked).toEqual(operator)
    expect(picked).not.toBe(operator)
  })
})

describe("permissionSummary", () => {
  it("says Read only for a read-only token", () => {
    expect(permissionSummary(["read"])).toBe("Read only")
  })
  it("lists the rest by name", () => {
    expect(permissionSummary(["read", "backup"])).toBe("Read everything, Download backups")
  })
})

describe("isExpired", () => {
  const token = (expiresAt: string | null) => ({ expiresAt }) as ApiToken
  it("never expires without a date", () => {
    expect(isExpired(token(null), Date.now())).toBe(false)
  })
  it("expires at its date", () => {
    expect(isExpired(token("2026-01-01T00:00:00Z"), Date.parse("2026-01-02T00:00:00Z"))).toBe(true)
    expect(isExpired(token("2026-01-03T00:00:00Z"), Date.parse("2026-01-02T00:00:00Z"))).toBe(false)
  })
})
