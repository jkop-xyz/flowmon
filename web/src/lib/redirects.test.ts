import { describe, expect, it } from "vitest"

import { redirects, redirectTarget } from "@/lib/redirects"

/** One old address per row of the table (with a deep link where the row has one), and where it must land. */
const cases: { from: string; url: string; lands: string }[] = [
  { from: "/exporters", url: "/exporters", lands: "/sources" },
  { from: "/exporters", url: "/exporters?exporter=192.0.2.1#classification-history-192.0.2.1", lands: "/sources?exporter=192.0.2.1#classification-history-192.0.2.1" },
  { from: "/exporters/*", url: "/exporters/192.0.2.1", lands: "/sources" },
  { from: "/settings/collector", url: "/settings/collector", lands: "/sources" },
  { from: "/settings/learning-period", url: "/settings/learning-period", lands: "/notifications/rules" },
  { from: "/settings/databases", url: "/settings/databases", lands: "/settings/stores" },
  { from: "/settings/sources/:kind", url: "/settings/sources/adguard", lands: "/sources#kind-adguard" },
  { from: "/settings/sources/:kind", url: "/settings/sources/snmp?source=new", lands: "/sources?snmp=new#kind-snmp" },
  { from: "/settings/sources/:kind", url: "/settings/sources/snmp?source=router-1", lands: "/sources?snmp=router-1#kind-snmp" },
]

describe("redirects", () => {
  it("has a case for every row", () => {
    expect(new Set(cases.map((c) => c.from))).toEqual(new Set(redirects.map((r) => r.from)))
  })

  it.each(cases)("$url lands on $lands", ({ url, lands }) => {
    const u = new URL(url, "http://flowmon.test")
    expect(redirectTarget(u.pathname, u.search, u.hash)).toBe(lands)
  })

  it("leaves other addresses alone", () => {
    for (const path of ["/sources", "/settings/retention", "/snmp/router-1"]) {
      expect(redirectTarget(path, "", "")).toBeUndefined()
    }
  })
})
