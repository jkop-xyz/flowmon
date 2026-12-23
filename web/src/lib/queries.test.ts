import { describe, expect, it } from "vitest"

import * as q from "./queries"
import { logsApi } from "./logs"
import { parseTimeRange } from "./time-range"

const parse = (search: string) => parseTimeRange(new URLSearchParams(search))
const live = parse("range=1h")
const past = parse("from=2020-01-01T08:00:00Z&to=2020-01-01T09:00:00Z")
const filters = {}
const none = new URLSearchParams()

/** Every query of a range, built for one range. `polls` is how often a live range asks; false for a view that doesn't poll. */
type Built = [{ queryKey: readonly unknown[]; refetchInterval?: unknown }, number | false]
const ofRange = (range: ReturnType<typeof parse>): Record<string, Built> => ({
  bandwidth: [q.bandwidthQuery(range, ""), 30_000],
  top: [q.topQuery(range, "devices", ""), 30_000],
  topAll: [q.topAllQuery(range, "devices", ""), 60_000],
  topCountries: [q.topCountriesQuery(range, ""), 30_000],
  quiet: [q.quietDevicesQuery(range, true), 60_000],
  overview: [q.networkOverviewQuery(range), 30_000],
  dns: [q.dnsQuery(range), 30_000],
  dnsServers: [q.dnsServersQuery(range, "h"), 60_000],
  domains: [q.domainsQuery(range, ""), 60_000],
  hostTraffic: [q.hostTrafficQuery(range, "h", ""), 60_000],
  hostSummary: [q.hostSummaryQuery(range, "h", ""), 60_000],
  hostPeers: [q.hostPeersQuery(range, "h", ""), 60_000],
  remoteIPs: [q.remoteIPsQuery(range, "", "bytes", false), 60_000],
  remoteIP: [q.remoteIPQuery(range, "i", ""), 60_000],
  remoteFlows: [q.remoteFlowsQuery(range, "i", ""), 60_000],
  interfaceSeries: [q.interfaceSeriesQuery(range, "s", 1), 60_000],
  deviceHealth: [q.deviceHealthQuery(range, "s"), 60_000],
  deviceLogs: [q.deviceLogsQuery(range, logsApi, "m", true), 60_000],
  logCount: [q.logCountQuery(range, "device", "m", true), 60_000],
  histogram: [q.logHistogramQuery(range, 15_000, {}, () => none), 15_000],
  activity: [q.activityEventsQuery(range, { kind: "", device: "", problemsOnly: false, pageSize: 50 }), 30_000],
  explorer: [
    q.explorerFlowsQuery(range, { exporter: "", filters, sort: "end", asc: false, size: 50, page: 0, enabled: true }),
    false,
  ],
  groups: [q.explorerGroupsQuery(range, { exporter: "", filters, group: "host", enabled: true }), false],
  lines: [q.logLinesQuery(range, logsApi, { tailQuery: "", filterQuery: none, enabled: true, ms: false }), false],
  facets: [q.logFacetsQuery(range, logsApi, "", none), false],
  groupLines: [q.logGroupLinesQuery(range, logsApi, "host", "v", none, true), false],
})

describe("queries of a range", () => {
  it("poll a live range as often as the view says", () => {
    for (const [name, [options, ms]] of Object.entries(ofRange(live))) {
      expect([name, options.refetchInterval]).toEqual([name, ms])
    }
  })

  it("never poll a window in the past", () => {
    for (const [name, [options]] of Object.entries(ofRange(past))) {
      expect([name, options.refetchInterval]).toEqual([name, false])
    }
  })

  it("are keyed by the range, so the next range is another query", () => {
    for (const [name, [options]] of Object.entries(ofRange(live))) {
      expect([name, options.queryKey]).toEqual([name, expect.arrayContaining(["1h"])])
    }
  })
})

describe("one resource, one setting", () => {
  it("asks for the same status wherever it is read", () => {
    expect(q.statusQuery().refetchInterval).toBe(15_000)
    expect(q.statusQuery().queryKey).toEqual(["status"])
  })

  it("keeps the Rules, Channels and Reports as drifted copies did, at one setting", () => {
    expect(q.notificationRulesQuery().staleTime).toBe(60_000)
    expect(q.notificationChannelsQuery().refetchInterval).toBe(60_000)
    expect(q.notificationReportsQuery().refetchInterval).toBe(30_000)
  })

  it("shares the Interfaces of an Exporter between the list, the section and setup", () => {
    expect(q.interfacesQuery("192.0.2.1").queryKey).toEqual(["interfaces", "192.0.2.1"])
  })

  it("keeps its keys for what invalidates by resource", () => {
    expect(q.usersQuery().queryKey).toEqual(q.roots.users)
    expect(q.sessionQuery().queryKey).toEqual(q.roots.session)
    expect(q.topQuery(live, "devices", "").queryKey.slice(0, 1)).toEqual(q.roots.top)
  })
})
