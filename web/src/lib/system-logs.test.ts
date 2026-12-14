import { describe, expect, it } from "vitest"

import { formatRevert } from "@/lib/system-logs"

describe("when the level goes back", () => {
  const now = "2026-12-08T10:00:00Z"
  it("counts down by the server's clock", () => {
    expect(formatRevert("2026-12-08T10:15:00Z", now)).toBe("15 minutes")
    expect(formatRevert("2026-12-08T10:14:10Z", now)).toBe("15 minutes")
    expect(formatRevert("2026-12-08T11:05:00Z", now)).toBe("1 hour 5 minutes")
    expect(formatRevert("2026-12-08T11:00:00Z", now)).toBe("1 hour")
    expect(formatRevert("2026-12-08T10:00:20Z", now)).toBe("1 minute")
  })
  it("says so when it is about to", () => {
    expect(formatRevert("2026-12-08T09:59:00Z", now)).toBe("less than a minute")
  })
})
