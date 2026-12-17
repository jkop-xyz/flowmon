import { describe, expect, it } from "vitest"

// Berlin set its clocks forward at 02:00 on 29 March 2026, so 02:00 to 02:59 never happened.
process.env.TZ = "Europe/Berlin"

import { parseCustomWindow } from "./time-range"

describe("a Custom window over the spring clock change", () => {
  const now = new Date(2026, 3, 1, 12, 0).getTime()

  it("says so about a start that never happened, rather than that the end is before it", () => {
    const r = parseCustomWindow("2026-03-29T02:30", "2026-03-29T03:10", now)
    expect(r.window).toBeUndefined()
    expect(r.errors.from).toMatch(/doesn't exist/)
    expect(r.errors.to).toBeUndefined()
  })

  it("says so about an end that never happened", () => {
    const r = parseCustomWindow("2026-03-29T01:00", "2026-03-29T02:15", now)
    expect(r.errors.to).toMatch(/doesn't exist/)
  })

  it("takes the times either side of it", () => {
    const r = parseCustomWindow("2026-03-29T01:30", "2026-03-29T03:30", now)
    expect(r.errors).toEqual({})
    expect(r.window?.to.getTime()).toBeGreaterThan(r.window!.from.getTime())
  })
})
