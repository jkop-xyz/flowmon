import { describe, expect, it } from "vitest"

import { redirects, redirectTarget } from "@/lib/redirects"

/** One old address per row of the table (with a deep link where the row has one), and where it must land. */
const cases: { from: string; url: string; lands: string }[] = [
  { from: "/exporters", url: "/exporters", lands: "/sources" },
  { from: "/exporters", url: "/exporters?exporter=192.0.2.1#classification-history-192.0.2.1", lands: "/sources?exporter=192.0.2.1#classification-history-192.0.2.1" },
  { from: "/exporters/*", url: "/exporters/192.0.2.1", lands: "/sources" },
  { from: "/settings/collector", url: "/settings/collector", lands: "/sources" },
  { from: "/settings/learning-period", url: "/settings/learning-period", lands: "/notifications/rules#learning-period" },
  { from: "/settings/databases", url: "/settings/databases", lands: "/settings#flow-store" },
  { from: "/settings/local-networks", url: "/settings/local-networks", lands: "/settings#local-networks" },
  { from: "/settings/internet-line", url: "/settings/internet-line", lands: "/settings#internet-line" },
  { from: "/settings/public-url", url: "/settings/public-url", lands: "/settings#public-url" },
  { from: "/settings/service-names", url: "/settings/service-names", lands: "/settings#service-names" },
  { from: "/settings/geoip", url: "/settings/geoip", lands: "/settings#geoip" },
  { from: "/settings/retention", url: "/settings/retention", lands: "/settings#retention" },
  { from: "/settings/stores", url: "/settings/stores?x=1", lands: "/settings#flow-store" },
  { from: "/settings/sso", url: "/settings/sso", lands: "/settings#sso" },
  { from: "/notifications/activity", url: "/notifications/activity", lands: "/activity" },
  { from: "/notifications/activity", url: "/notifications/activity?kind=bypass&problems=1&range=24h#e-1", lands: "/activity?kind=bypass&problems=1&range=24h#e-1" },
  { from: "/system-logs", url: "/system-logs", lands: "/settings/diagnostics" },
  { from: "/system-logs", url: "/system-logs?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z&q=collector#x", lands: "/settings/diagnostics?from=2026-12-07T09:20:00Z&to=2026-12-07T09:35:00Z&q=collector#x" },
  { from: "/notifications", url: "/notifications?rule=7#r-7", lands: "/notifications/rules?rule=7#r-7" },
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
    for (const path of ["/sources", "/settings", "/settings/users", "/settings/diagnostics", "/snmp/router-1"]) {
      expect(redirectTarget(path, "", "")).toBeUndefined()
    }
  })
})
