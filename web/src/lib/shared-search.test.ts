import { describe, expect, it } from "vitest"

import { carryShared } from "@/lib/shared-search"

const page = "?range=7d&exporter=192.0.2.1&host=192.0.2.44&page=3&tab=flows"

describe("a link from a page with a time range, an Exporter and filters", () => {
  it("keeps the time range and Exporter, and what the link names", () => {
    expect(carryShared("/hosts", page)).toEqual({ pathname: "/hosts", search: "?range=7d&exporter=192.0.2.1" })
    expect(carryShared("/sources?adguard=d1#kind-adguard", page)).toEqual({
      pathname: "/sources",
      search: "?range=7d&exporter=192.0.2.1&adguard=d1",
      hash: "#kind-adguard",
    })
    expect(carryShared({ pathname: "/logs", search: "?field=a%3D1&field=b%3D2" }, page).search).toBe("?range=7d&exporter=192.0.2.1&field=a%3D1&field=b%3D2")
  })

  it("lets the link's own Exporter win", () => {
    expect(carryShared("/flows?exporter=192.0.2.2", page).search).toBe("?range=7d&exporter=192.0.2.2")
  })

  it("leaves a link with a window or preset of its own as it is", () => {
    const event = "?from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z"
    expect(carryShared(`/hosts/192.0.2.44${event}`, page)).toEqual({ pathname: "/hosts/192.0.2.44", search: event })
    expect(carryShared("/?range=1h", page).search).toBe("?range=1h")
  })

  it("keeps the whole query for an anchor on the same page", () => {
    expect(carryShared({ hash: "two-factor" }, page)).toEqual({ search: page, hash: "two-factor" })
    expect(carryShared("#retention", page)).toEqual({ search: page, hash: "#retention" })
  })

  it("adds nothing when the page has nothing to share", () => {
    expect(carryShared("/remote/2001:db8::1", "?page=3").search).toBe("")
  })
})
