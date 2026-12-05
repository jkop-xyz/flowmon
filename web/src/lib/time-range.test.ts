import { describe, expect, it } from "vitest"

import { formatWindow } from "./format"
import { parseTimeRange, resolveRange, timeRangePresets, windowSearch } from "./time-range"

const parse = (search: string) => parseTimeRange(new URLSearchParams(search))

describe("parseTimeRange", () => {
  it("reads a preset from ?range=", () => {
    const r = parse("range=6h")
    expect(r.value).toBe("6h")
    expect(r.phrase).toBe("last 6 hours")
    expect(r.window).toBeUndefined()
  })

  it("falls back to the last hour for no or an unknown preset", () => {
    expect(parse("").value).toBe("1h")
    expect(parse("range=nope").value).toBe("1h")
  })

  it("reads an exact window from ?from= and ?to=", () => {
    const r = parse("from=2026-12-05T08:55:00Z&to=2026-12-05T09:04:00Z")
    expect(r.window).toEqual({ from: new Date("2026-12-05T08:55:00Z"), to: new Date("2026-12-05T09:04:00Z") })
    expect(r.value).toBe("2026-12-05T08:55:00Z/2026-12-05T09:04:00Z")
    expect(r.ms).toBe(9 * 60_000)
    expect(r.label).toBe(r.phrase)
  })

  it("lets the window win over ?range=", () => {
    const r = parse("range=6h&from=2026-12-05T08:55:00Z&to=2026-12-05T09:04:00Z")
    expect(r.window).toBeDefined()
  })

  it.each([
    ["only one end", "from=2026-12-05T08:55:00Z"],
    ["unparseable", "from=yesterday&to=today"],
    ["not in UTC seconds", "from=2026-12-05T08:55:00%2B01:00&to=2026-12-05T09:04:00Z"],
    ["impossible date", "from=2026-13-45T08:55:00Z&to=2026-13-46T08:55:00Z"],
    ["reversed", "from=2026-12-05T09:04:00Z&to=2026-12-05T08:55:00Z"],
    ["empty", "from=2026-12-05T09:04:00Z&to=2026-12-05T09:04:00Z"],
    ["far longer than 90 days", "from=2026-01-01T00:00:00Z&to=2026-12-05T00:00:00Z"],
  ])("ignores a window that is %s and uses the preset", (_, search) => {
    const r = parse(`range=24h&${search}`)
    expect(r.window).toBeUndefined()
    expect(r.value).toBe("24h")
  })

  it("accepts a window of exactly 90 days", () => {
    expect(parse("from=2026-09-06T00:00:00Z&to=2026-12-05T00:00:00Z").window).toBeDefined()
  })

  it("accepts all of the 90-day chart selected, snapped out to whole hours", () => {
    expect(parse("from=2026-09-05T22:00:00Z&to=2026-12-05T01:00:00Z").window).toBeDefined()
  })
})

describe("resolveRange", () => {
  const now = Date.UTC(2026, 11, 5, 12, 0, 0)

  it("ends a preset at now", () => {
    const hour = timeRangePresets.find((p) => p.value === "1h")!
    expect(resolveRange(hour, now)).toEqual({ from: new Date(now - 3_600_000), to: new Date(now) })
  })

  it("returns a window as it is, whatever now is", () => {
    const r = parse("from=2026-12-05T08:55:00Z&to=2026-12-05T09:04:00Z")
    expect(resolveRange(r, now)).toEqual({ from: new Date("2026-12-05T08:55:00Z"), to: new Date("2026-12-05T09:04:00Z") })
  })
})

describe("formatWindow", () => {
  it("is compact within a day", () => {
    const label = formatWindow(new Date(2026, 11, 5, 8, 55), new Date(2026, 11, 5, 9, 4), "en-GB")
    expect(label).toBe("5 Dec, 08:55–09:04")
  })

  it("names both days across midnight", () => {
    const label = formatWindow(new Date(2026, 11, 5, 22, 0), new Date(2026, 11, 6, 1, 0), "en-GB")
    expect(label).toBe("5 Dec 22:00 – 6 Dec 01:00")
  })
})

describe("windowSearch", () => {
  it("carries the window and keeps the other parameters", () => {
    const search = windowSearch("?exporter=10.0.0.1&host=a", new Date("2026-12-05T08:55:00Z"), new Date("2026-12-05T09:04:00Z"))
    expect(search.startsWith("?")).toBe(true)
    const params = new URLSearchParams(search)
    expect(params.get("from")).toBe("2026-12-05T08:55:00Z")
    expect(params.get("to")).toBe("2026-12-05T09:04:00Z")
    expect(params.get("exporter")).toBe("10.0.0.1")
    expect(params.get("host")).toBe("a")
  })

  it("replaces a preset or an earlier window", () => {
    const search = windowSearch(
      "range=7d&from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z",
      new Date("2026-12-05T08:55:00Z"),
      new Date("2026-12-05T09:04:00Z"),
    )
    expect(new URLSearchParams(search).get("range")).toBeNull()
    expect(parse(search).window?.from).toEqual(new Date("2026-12-05T08:55:00Z"))
  })

  it("rounds to whole seconds, outward", () => {
    const search = windowSearch("", new Date("2026-12-05T08:55:00.900Z"), new Date("2026-12-05T09:04:00.100Z"))
    const params = new URLSearchParams(search)
    expect(params.get("from")).toBe("2026-12-05T08:55:00Z")
    expect(params.get("to")).toBe("2026-12-05T09:04:01Z")
  })
})
