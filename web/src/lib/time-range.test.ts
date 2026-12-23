import { describe, expect, it } from "vitest"

import { formatWindow } from "./format"
import { isPastWindow, liveLike, parseCustomWindow, parseTimeRange, pollEvery, resolveRange, timeRangePresets, toLocalInput, windowKey, windowSearch, zoomOutOf } from "./time-range"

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
    expect(r.phrase).toBe(formatWindow(r.window!.from, r.window!.to))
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

  it("opens a selection of all of the 90-day chart, which reaches a step past 90 days, on 90 days", () => {
    const from = new Date("2026-09-05T22:00:00Z")
    const to = new Date("2026-12-05T01:00:00Z")
    const r = parse(windowSearch("", from, to).slice(1))
    expect(r.window?.to).toEqual(to)
    expect(r.ms).toBe(90 * 24 * 3_600_000)
    expect(r.value).toBe(windowKey(from, to))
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
  it("carries the window and the Exporter, and not the page's own filters", () => {
    const search = windowSearch("?exporter=10.0.0.1&host=a", new Date("2026-12-05T08:55:00Z"), new Date("2026-12-05T09:04:00Z"))
    expect(search.startsWith("?")).toBe(true)
    const params = new URLSearchParams(search)
    expect(params.get("from")).toBe("2026-12-05T08:55:00Z")
    expect(params.get("to")).toBe("2026-12-05T09:04:00Z")
    expect(params.get("exporter")).toBe("10.0.0.1")
    expect(params.has("host")).toBe(false)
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

describe("formatWindow with now", () => {
  const now = new Date(2026, 11, 17, 18, 0)

  it("says Today for a window of today", () => {
    expect(formatWindow(new Date(2026, 11, 17, 17, 0), new Date(2026, 11, 17, 17, 10), "en-GB", now)).toBe("Today 17:00–17:10")
  })

  it("keeps the date for another day, and says Today only for the end that is", () => {
    expect(formatWindow(new Date(2026, 11, 16, 17, 0), new Date(2026, 11, 16, 17, 10), "en-GB", now)).toBe("16 Dec, 17:00–17:10")
    expect(formatWindow(new Date(2026, 11, 16, 17, 0), new Date(2026, 11, 17, 9, 0), "en-GB", now)).toBe("16 Dec 17:00 – Today 09:00")
  })
})

describe("the label of a window", () => {
  it("names a window of today by its times, and its phrase keeps the date", () => {
    const from = new Date()
    from.setHours(0, 0, 0, 0)
    const to = new Date(from.getTime() + 600_000)
    const r = parse(windowSearch("", from, to).slice(1))
    expect(r.label.startsWith("Today ")).toBe(true)
    expect(r.phrase.startsWith("Today")).toBe(false)
  })
})

describe("zoomOutOf", () => {
  const now = Date.UTC(2026, 11, 17, 12, 0, 0)

  it("steps a preset to the next larger one, and stops at the longest", () => {
    expect(zoomOutOf(parse("range=1h"), now)).toEqual({ preset: "6h" })
    expect(zoomOutOf(parse("range=15m"), now)).toEqual({ preset: "1h" })
    expect(zoomOutOf(parse("range=90d"), now)).toBeUndefined()
  })

  it("doubles a window around its middle", () => {
    const r = parse("from=2026-12-17T08:00:00Z&to=2026-12-17T09:00:00Z")
    expect(zoomOutOf(r, now)).toEqual({ from: new Date("2026-12-17T07:30:00Z"), to: new Date("2026-12-17T09:30:00Z") })
  })

  it("ends no later than now, and keeps twice its length", () => {
    const r = parse("from=2026-12-17T11:40:00Z&to=2026-12-17T11:58:00Z")
    expect(zoomOutOf(r, now)).toEqual({ from: new Date("2026-12-17T11:24:00Z"), to: new Date("2026-12-17T12:00:00Z") })
  })

  it("keeps twice its length at the live edge by starting earlier", () => {
    const edge = Date.UTC(2026, 11, 17, 8, 12, 0)
    const r = parse("from=2026-12-17T08:00:00Z&to=2026-12-17T08:10:00Z")
    const z = zoomOutOf(r, edge)
    expect(z).toEqual({ from: new Date("2026-12-17T07:52:00Z"), to: new Date("2026-12-17T08:12:00Z") })
  })

  it("keeps twice its length for a window that ends at now", () => {
    const r = parse("from=2026-12-17T11:50:00Z&to=2026-12-17T12:00:00Z")
    expect(zoomOutOf(r, now)).toEqual({ from: new Date("2026-12-17T11:40:00Z"), to: new Date("2026-12-17T12:00:00Z") })
  })

  it("is not longer than 90 days", () => {
    const r = parse("from=2026-10-01T00:00:00Z&to=2026-12-01T00:00:00Z")
    const z = zoomOutOf(r, now) as { from: Date; to: Date }
    expect(z.to.getTime() - z.from.getTime()).toBe(90 * 24 * 3_600_000)
  })

  it("is not offered for a window that cannot grow", () => {
    const r = parse("from=2026-09-18T12:00:00Z&to=2026-12-17T12:00:00Z")
    expect(zoomOutOf(r, now)).toBeUndefined()
  })
})

describe("polling a window", () => {
  const now = Date.UTC(2026, 11, 17, 12, 0, 0)

  it("is live for a preset and for a window that ended a moment ago", () => {
    expect(isPastWindow(parse("range=1h"), now)).toBe(false)
    expect(isPastWindow(parse("from=2026-12-17T11:00:00Z&to=2026-12-17T11:59:00Z"), now)).toBe(false)
  })

  it("stops for a window that ended earlier", () => {
    const r = parse("from=2026-12-17T08:00:00Z&to=2026-12-17T09:00:00Z")
    expect(isPastWindow(r, now)).toBe(true)
  })

  it("polls a preset at the interval asked and a past window never", () => {
    expect(pollEvery(parse("range=1h"), 30_000)).toBe(30_000)
    expect(pollEvery(parse("from=2020-01-01T08:00:00Z&to=2020-01-01T09:00:00Z"), 30_000)).toBe(false)
  })
})

describe("liveLike", () => {
  it("is the shortest preset that covers the window", () => {
    expect(liveLike(parse("from=2026-12-17T08:00:00Z&to=2026-12-17T08:10:00Z")).value).toBe("15m")
    expect(liveLike(parse("from=2026-12-17T08:00:00Z&to=2026-12-17T13:00:00Z")).value).toBe("6h")
    expect(liveLike(parse("from=2026-09-18T08:00:00Z&to=2026-12-17T08:00:00Z")).value).toBe("90d")
  })
})

describe("parseCustomWindow", () => {
  const now = new Date(2026, 11, 17, 18, 0).getTime()

  it("reads local times to the minute", () => {
    const r = parseCustomWindow("2026-12-17T17:00", "2026-12-17T17:10", now)
    expect(r.errors).toEqual({})
    expect(r.window).toEqual({ from: new Date(2026, 11, 17, 17, 0), to: new Date(2026, 11, 17, 17, 10) })
  })

  it("round-trips through the input's own format", () => {
    expect(toLocalInput(new Date(2026, 11, 17, 7, 5))).toBe("2026-12-17T07:05")
  })

  it.each([
    ["no start", "", "2026-12-17T17:10", { from: "Enter a start time" }],
    ["no end", "2026-12-17T17:00", "", { to: "Enter an end time" }],
    ["an end in the future", "2026-12-17T17:00", "2026-12-17T18:30", { to: "The end can't be in the future" }],
    ["an end before the start", "2026-12-17T17:10", "2026-12-17T17:00", { to: "The end must be after the start" }],
    ["an empty window", "2026-12-17T17:00", "2026-12-17T17:00", { to: "The end must be after the start" }],
    ["more than 90 days", "2026-01-01T00:00", "2026-12-17T17:00", { to: "A window can be at most 90 days long" }],
  ])("refuses %s", (_, from, to, errors) => {
    const r = parseCustomWindow(from, to, now)
    expect(r.window).toBeUndefined()
    expect(r.errors).toEqual(errors)
  })
})
