/**
 * Every query the app runs: its key, its fetcher and how it polls and caches, in one place. A component
 * calls `useQuery(xQuery(...))`, and what invalidates or writes a query reads `xQuery(...).queryKey`, so
 * the two can't drift. A key's first element names the resource, so `invalidateQueries({ queryKey: roots.x })`
 * reaches every query of it. No other file writes a `queryKey` or `queryFn` (see queries-rules.test.ts).
 *
 * A query of a time range is built by `rangeQuery` or `rangeInfiniteQuery`, the only code that reads
 * the range's identity: they set `refetchInterval` with `pollEvery`, so a window in the past is not polled.
 */
import { infiniteQueryOptions, keepPreviousData, queryOptions, type QueryFunctionContext } from "@tanstack/react-query"

import {
  fetchBandwidth,
  fetchChannelKinds,
  fetchClassificationHistory,
  fetchDevice,
  fetchDeviceHealth,
  fetchDeviceLabels,
  fetchDevicesAt,
  fetchDNS,
  fetchDNSServers,
  fetchDomains,
  fetchEventDigest,
  fetchExporterOptions,
  fetchExporters,
  fetchFirstSeen,
  fetchFlow,
  fetchFlowGroups,
  fetchFlows,
  fetchFlowStore,
  fetchGeoIP,
  fetchGettingStarted,
  fetchHealth,
  fetchHostLabels,
  fetchHostNames,
  fetchHostPeers,
  fetchHostSummary,
  fetchHostTraffic,
  fetchInterfaces,
  fetchInterfaceSeries,
  fetchLogStore,
  fetchLogStoreSizes,
  fetchOldFlowData,
  fetchNetworkOverview,
  fetchNotificationEvents,
  fetchNotificationMutes,
  fetchNotificationRules,
  fetchNotificationUsers,
  fetchOverviewLayout,
  fetchQuietDevices,
  fetchRDAP,
  fetchReconciliation,
  fetchRemoteIP,
  fetchRemoteIPs,
  fetchRemoteNames,
  fetchReportSections,
  fetchReports,
  fetchReverseDNS,
  fetchRouterOS,
  fetchRuleTemplates,
  fetchServiceNames,
  fetchSettings,
  fetchSNMP,
  fetchSNMPDevice,
  fetchSources,
  fetchStatus,
  fetchStorage,
  fetchTop,
  fetchUsageNow,
  fetchUserEmailChannel,
  lookupServiceNames,
  previewMessage,
  sharedChannels,
  myNotifications,
  type FlowFilters,
  type FlowGroupBy,
  type FlowKind,
  type HostName,
  type TopDimension,
  type NotificationRule,
  type UserNotificationsApi,
} from "@/lib/api"
import { fetchAudit, fetchLastAuditChange, type AuditFilters } from "@/lib/audit"
import { fetchSession, fetchSetupStatus } from "@/lib/auth"
import { batcher } from "@/lib/batcher"
import { fetchSearch } from "@/lib/search"
import { fetchMySSO, fetchSignInMethods, fetchSSOSettings } from "@/lib/sso"
import { fetchTokens, fetchUserTokens } from "@/lib/tokens"
import { fetchTwoFactor, fetchTwoFactorPolicy } from "@/lib/two-factor"
import { fetchProfile, fetchSessions, fetchUsers } from "@/lib/users"
import { fetchLogCount, fetchLogDeleteCount, fetchLogFacets, fetchLogHistogram, fetchLogs, fetchLogSession, type LogApi } from "@/lib/logs"
import { fetchSystemLogLevel } from "@/lib/system-logs"
import { pollEvery, resolveRange, type TimeRange } from "@/lib/time-range"
import type { Dimension } from "@/lib/logs"

const minute = 60_000

/** The first element of every key of a resource: what `invalidateQueries` takes to reach all of them. */
export const roots = {
  audit: ["audit"],
  bandwidth: ["bandwidth"],
  device: ["device"],
  domains: ["domains"],
  exporters: ["exporters"],
  exporterOptions: ["exporter-options"],
  serviceNames: ["service-names"],
  session: ["session"],
  sessions: ["sessions"],
  setup: ["setup"],
  status: ["status"],
  top: ["top"],
  users: ["users"],
  signInMethods: ["sign-in-methods"],
  mySSO: ["my-sso"],
  twoFactor: ["two-factor"],
  hostLabels: ["host-labels"],
  hostNames: ["host-names"],
  hostSummary: ["host-summary"],
  hostTraffic: ["host-traffic"],
  hostPeers: ["host-peers"],
  logCount: ["log-count"],
  logStore: ["log-store"],
  flowStore: ["flow-store"],
} as const

/** Reaches everything read from a log API: the lines, their facets, groups and chart. */
export const logsRoot = (api: LogApi) => [api.base]

// ---------------------------------------------------------------------------------------------
// Time ranges
// ---------------------------------------------------------------------------------------------

/** The polling of a range's data: `ms`, none for a window in the past, and none at all for `false`. */
const pollOf = (range: TimeRange, ms: number | false) => (ms === false ? false : pollEvery(range, ms))

type RangeQueryOptions<TData, TKey extends readonly unknown[]> = {
  queryFn: (context: QueryFunctionContext<TKey>) => Promise<TData>
  enabled?: boolean
  /** Keep showing the last answer while the next range loads; the card dims itself with `refreshing`. */
  keep?: boolean
}

/**
 * A query of a time range. `key` is given the range's identity (`range.value`) and builds the key; the
 * polling is `pollEvery(range, ms)`, or `false` for a view that doesn't poll.
 */
function rangeQuery<TData, const TKey extends readonly unknown[]>(
  range: TimeRange,
  ms: number | false,
  key: (range: string) => TKey,
  { queryFn, enabled, keep }: RangeQueryOptions<TData, TKey>,
) {
  return queryOptions({
    queryKey: key(range.value),
    queryFn,
    enabled,
    refetchInterval: pollOf(range, ms),
    placeholderData: keep ? keepPreviousData : undefined,
  })
}

/** `rangeQuery`, for a list loaded page by page. */
function rangeInfiniteQuery<TData, TPage, const TKey extends readonly unknown[]>(
  range: TimeRange,
  ms: number | false,
  key: (range: string) => TKey,
  o: {
    queryFn: (context: QueryFunctionContext<TKey, TPage>) => Promise<TData>
    initialPageParam: TPage
    getNextPageParam: (last: TData, pages: TData[]) => TPage | undefined
    enabled?: boolean
    keep?: boolean
    /** Polls only while one page is loaded: a poll fetches every page again. */
    pollOnePage?: boolean
  },
) {
  const poll = pollOf(range, ms)
  return infiniteQueryOptions({
    queryKey: key(range.value),
    queryFn: o.queryFn,
    initialPageParam: o.initialPageParam,
    getNextPageParam: o.getNextPageParam,
    enabled: o.enabled,
    refetchInterval: poll && o.pollOnePage ? (q) => ((q.state.data?.pages.length ?? 0) > 1 ? false : poll) : poll,
    placeholderData: o.keep ? keepPreviousData : undefined,
  })
}

const resolved = (range: TimeRange, exporter: string | undefined) => ({ ...resolveRange(range), exporter })

export const bandwidthQuery = (range: TimeRange, exporter: string | undefined) =>
  rangeQuery(range, 30_000, (r) => ["bandwidth", r, exporter], {
    queryFn: ({ signal }) => fetchBandwidth(resolved(range, exporter), signal),
    keep: true,
  })

/** The Overview's top lists, by `dimension`. */
export const topQuery = (range: TimeRange, dimension: TopDimension, exporter: string | undefined) =>
  rangeQuery(range, 30_000, (r) => ["top", dimension, r, exporter], {
    queryFn: ({ signal }) => fetchTop(dimension, resolved(range, exporter), signal),
    keep: true,
  })

/** Up to 300 of a Devices-page list: the table that sorts, filters and pages in the browser. */
export const topAllQuery = (range: TimeRange, dimension: TopDimension, exporter: string | undefined) =>
  rangeQuery(range, minute, (r) => ["top", dimension, r, exporter, "all"], {
    queryFn: ({ signal }) => fetchTop(dimension, resolved(range, exporter), signal, 300),
    keep: true,
  })

export const topCountriesQuery = (range: TimeRange, exporter: string | undefined) =>
  rangeQuery(range, 30_000, (r) => ["top", "countries", r, exporter], {
    queryFn: ({ signal }) => fetchTop("countries", resolved(range, exporter), signal, 300),
    keep: true,
  })

export const quietDevicesQuery = (range: TimeRange, enabled: boolean) =>
  rangeQuery(range, minute, (r) => ["quiet-devices", r], {
    queryFn: ({ signal }) => fetchQuietDevices(resolveRange(range), signal),
    enabled,
    keep: true,
  })

export const networkOverviewQuery = (range: TimeRange) =>
  rangeQuery(range, 30_000, (r) => ["overview-network", r], {
    queryFn: ({ signal }) => fetchNetworkOverview(resolveRange(range), signal),
    keep: true,
  })

export const dnsQuery = (range: TimeRange, opts: { host?: string; domain?: string } = {}) =>
  rangeQuery(range, 30_000, (r) => ["dns", r, opts.host, opts.domain], {
    queryFn: ({ signal }) => fetchDNS(resolveRange(range), opts, signal),
    keep: true,
  })

export const dnsServersQuery = (range: TimeRange, host: string) =>
  rangeQuery(range, minute, (r) => ["dns-servers", host, r], {
    queryFn: ({ signal }) => fetchDNSServers(host, resolveRange(range), signal),
  })

export const domainsQuery = (range: TimeRange, exporter: string, host?: string) =>
  rangeQuery(range, minute, (r) => ["domains", r, exporter, host], {
    queryFn: ({ signal }) => fetchDomains(resolved(range, exporter), { host }, signal),
    keep: true,
  })

export const hostTrafficQuery = (range: TimeRange, host: string, exporter: string) =>
  rangeQuery(range, minute, (r) => ["host-traffic", host, r, exporter], {
    queryFn: ({ signal }) => fetchHostTraffic(host, resolved(range, exporter), signal),
    keep: true,
  })

export const hostSummaryQuery = (range: TimeRange, host: string, exporter: string) =>
  rangeQuery(range, minute, (r) => ["host-summary", host, r, exporter], {
    queryFn: ({ signal }) => fetchHostSummary(host, resolved(range, exporter), signal),
    keep: true,
  })

export const hostPeersQuery = (range: TimeRange, host: string, exporter: string) =>
  rangeQuery(range, minute, (r) => ["host-peers", host, r, exporter], {
    queryFn: ({ signal }) => fetchHostPeers(host, resolved(range, exporter), signal),
    keep: true,
  })

export const remoteIPsQuery = (range: TimeRange, exporter: string, by: string, asc: boolean) =>
  rangeQuery(range, minute, (r) => ["remote-ips", r, exporter, by, asc], {
    queryFn: ({ signal }) =>
      fetchRemoteIPs(resolved(range, exporter), by as Parameters<typeof fetchRemoteIPs>[1], asc, signal),
    keep: true,
  })

export const remoteIPQuery = (range: TimeRange, ip: string, exporter: string) =>
  rangeQuery(range, minute, (r) => ["remote-ip", ip, r, exporter], {
    queryFn: ({ signal }) => fetchRemoteIP(ip, resolved(range, exporter), signal),
    keep: true,
  })

export const remoteFlowsQuery = (range: TimeRange, ip: string, exporter: string) =>
  rangeQuery(range, minute, (r) => ["flows", "remote", ip, r, exporter], {
    queryFn: ({ signal }) =>
      fetchFlows(resolved(range, exporter), { remote: ip }, { sort: "end", asc: false, limit: 100, offset: 0 }, signal),
    keep: true,
  })

/** The Flow Explorer's page of Flows. It doesn't poll: a person is reading rows. */
export const explorerFlowsQuery = (
  range: TimeRange,
  p: {
    exporter: string
    filters: FlowFilters
    sort: string
    asc: boolean
    size: number
    page: number
    enabled: boolean
  },
) =>
  rangeQuery(range, false, (r) => ["flows", "explorer", r, p.exporter, p.filters, p.sort, p.asc, p.size, p.page], {
    queryFn: ({ signal }) =>
      fetchFlows(
        resolved(range, p.exporter),
        p.filters,
        {
          sort: p.sort as Parameters<typeof fetchFlows>[2]["sort"],
          asc: p.asc,
          limit: p.size,
          offset: p.page * p.size,
        },
        signal,
      ),
    enabled: p.enabled,
    keep: true,
  })

export const explorerGroupsQuery = (
  range: TimeRange,
  p: { exporter: string; filters: FlowFilters; group: string; enabled: boolean },
) =>
  rangeQuery(range, false, (r) => ["flows", "groups", r, p.exporter, p.filters, p.group], {
    queryFn: ({ signal }) => fetchFlowGroups(resolved(range, p.exporter), p.filters, p.group as FlowGroupBy, signal),
    enabled: p.enabled,
    keep: true,
  })

export const interfaceSeriesQuery = (range: TimeRange, id: string, ifIndex: number) =>
  rangeQuery(range, minute, (r) => ["interface-series", id, ifIndex, r], {
    queryFn: ({ signal }) => fetchInterfaceSeries(id, ifIndex, resolveRange(range), signal),
    keep: true,
  })

export const deviceHealthQuery = (range: TimeRange, id: string) =>
  rangeQuery(range, minute, (r) => ["device-health", id, r], {
    queryFn: ({ signal }) => fetchDeviceHealth(id, resolveRange(range), signal),
    keep: true,
  })

/** What a Device sent into the Log Store, newest five lines. */
export const deviceLogsQuery = (range: TimeRange, api: LogApi, mac: string, enabled: boolean) =>
  rangeQuery(range, minute, (r) => ["device-logs", mac, r], {
    queryFn: ({ signal }) => {
      const w = resolveRange(range)
      const q = new URLSearchParams({ device: mac, from: w.from.toISOString(), to: w.to.toISOString() })
      return fetchLogs(api, q, "", signal, 5)
    },
    enabled,
    keep: true,
  })

/** How many Log Lines mention an address or came from a Device, in the range. */
export const logCountQuery = (range: TimeRange, param: "mention" | "device", value: string, enabled: boolean) =>
  rangeQuery(range, minute, (r) => ["log-count", param, value, r], {
    queryFn: ({ signal }) => {
      const w = resolveRange(range)
      return fetchLogCount(
        new URLSearchParams({ [param]: value, from: w.from.toISOString(), to: w.to.toISOString() }),
        signal,
      )
    },
    enabled,
    keep: true,
  })

/** How many lines a delete would take. */
export const logDeleteCountQuery = (query: string, enabled: boolean) =>
  queryOptions({
    queryKey: ["log-count", "delete", query],
    queryFn: ({ signal }) => fetchLogDeleteCount(new URLSearchParams(query), signal),
    enabled,
    placeholderData: keepPreviousData,
    retry: false,
  })

export const logHistogramQuery = (
  range: TimeRange,
  ms: number,
  filters: unknown,
  query: (window: { from: Date; to: Date }) => URLSearchParams,
) =>
  rangeQuery(range, ms, (r) => ["/api/logs", "histogram", r, filters], {
    queryFn: ({ signal }) => fetchLogHistogram(query(resolveRange(range)), signal),
    keep: true,
  })

/** `q` over the range as it is now: a preset's end moves on, and `q` may be from an earlier render. */
function overRange(q: URLSearchParams, range: TimeRange): URLSearchParams {
  const { from, to } = resolveRange(range)
  const next = new URLSearchParams(q)
  next.set("from", from.toISOString())
  next.set("to", to.toISOString())
  return next
}

/** The filters of `q` alone, for a key: with a range that moves on, every render would be a new query. */
const withoutRange = (q: URLSearchParams) => [...q].filter(([k]) => k !== "from" && k !== "to").map((kv) => kv.join("=")).join("&")

/** `ms` is how often the lines are fetched again while one page of them is loaded. */
export const logLinesQuery = (
  range: TimeRange,
  api: LogApi,
  p: { tailQuery: string; filterQuery: URLSearchParams; enabled: boolean; ms: number | false },
) =>
  rangeInfiniteQuery(range, p.ms, (r) => [api.base, "lines", r, p.tailQuery], {
    queryFn: ({ pageParam, signal }) => fetchLogs(api, overRange(p.filterQuery, range), pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled: p.enabled,
    keep: true,
    pollOnePage: true,
  })

export const logFacetsQuery = (range: TimeRange, api: LogApi, tailQuery: string, filterQuery: URLSearchParams) =>
  rangeQuery(range, false, (r) => [api.base, "facets", r, tailQuery], {
    queryFn: ({ signal }) => fetchLogFacets(api, overRange(filterQuery, range), signal),
    keep: true,
  })

/** The lines of one group of a grouped Log Lines view, loaded when it opens. */
export const logGroupLinesQuery = (
  range: TimeRange,
  api: LogApi,
  dimension: Dimension,
  value: string,
  q: URLSearchParams,
  enabled: boolean,
) =>
  rangeInfiniteQuery(range, false, (r) => [api.base, "group", dimension, value, r, withoutRange(q)], {
    queryFn: ({ pageParam, signal }) => fetchLogs(api, overRange(q, range), pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled,
  })

/** The Activity feed: Events in the range, a page at a time. */
export const activityEventsQuery = (
  range: TimeRange,
  p: { kind: string; device: string; problemsOnly: boolean; pageSize: number },
) =>
  rangeInfiniteQuery(range, 30_000, (r) => ["notification-events", "activity", r, p.kind, p.device, p.problemsOnly], {
    initialPageParam: 0,
    queryFn: ({ signal, pageParam }) => {
      const { from, to } = resolveRange(range)
      return fetchNotificationEvents(
        {
          kind: p.kind,
          subject: p.device,
          problems: p.problemsOnly,
          from: from.toISOString(),
          to: new Date(to.getTime() + minute).toISOString(),
          limit: p.pageSize,
          offset: pageParam,
        },
        signal,
      )
    },
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((n, page) => n + page.events.length, 0)
      return last.events.length > 0 && loaded < last.total ? loaded : undefined
    },
    keep: true,
  })

// ---------------------------------------------------------------------------------------------
// Windows: an exact span the person picked, which no longer changes once it is past
// ---------------------------------------------------------------------------------------------

export const wanWindowTopQuery = (
  dimension: TopDimension,
  window: { from: number | string; to: number | string },
  exporter: string,
) =>
  queryOptions({
    queryKey: ["wan-window-top", dimension, window.from, window.to, exporter],
    queryFn: ({ signal }) =>
      fetchTop(dimension, { from: new Date(window.from), to: new Date(window.to), exporter }, signal, 5, {
        internet: true,
      }),
  })

type Span = Parameters<typeof fetchTop>[1]

export const windowTopQuery = (
  kind: "hosts" | "remotes",
  key: string,
  exporter: string,
  span: Span,
  enabled: boolean,
) =>
  queryOptions({
    queryKey: ["window-top", kind, key, exporter],
    queryFn: ({ signal }) => fetchTop(kind, span, signal, 1, { internet: true }),
    enabled,
    staleTime: minute,
    placeholderData: keepPreviousData,
  })

export const windowHostPeersQuery = (
  host: string,
  key: string,
  exporter: string,
  span: Parameters<typeof fetchHostPeers>[1],
) =>
  queryOptions({
    queryKey: ["host-peers", host, key, exporter],
    queryFn: ({ signal }) => fetchHostPeers(host, span, signal),
    enabled: host !== "",
    staleTime: minute,
    placeholderData: keepPreviousData,
  })

// ---------------------------------------------------------------------------------------------
// Session, status, settings
// ---------------------------------------------------------------------------------------------

const retryEvery = 3_000

export const healthQuery = (unreachable = false) =>
  queryOptions({
    queryKey: ["health"] as const,
    queryFn: ({ signal }) => fetchHealth(signal),
    // While Flowmon can't be reached the check asks every few seconds, so recovery shows within seconds.
    refetchInterval: unreachable ? 3_000 : 30_000,
  })

export const statusQuery = () =>
  queryOptions({ queryKey: ["status"], queryFn: ({ signal }) => fetchStatus(signal), refetchInterval: 15_000 })

export const setupStatusQuery = () =>
  queryOptions({
    queryKey: ["setup"],
    queryFn: ({ signal }) => fetchSetupStatus(signal),
    retry: false,
    refetchInterval: (query) => (query.state.status === "error" ? retryEvery : false),
  })

export const sessionQuery = (enabled = true) =>
  queryOptions({
    queryKey: ["session"],
    queryFn: ({ signal }) => fetchSession(signal),
    enabled,
    retry: false,
    staleTime: minute,
    // A failed first load asks again quickly; once loaded, a check that fails keeps what it knew.
    refetchInterval: (query) => (query.state.status === "error" ? retryEvery : minute),
  })

export const signInMethodsQuery = () =>
  queryOptions({ queryKey: ["sign-in-methods"], queryFn: ({ signal }) => fetchSignInMethods(signal), retry: false })

export const settingsQuery = () =>
  queryOptions({ queryKey: ["settings"], queryFn: ({ signal }) => fetchSettings(signal) })

export const profileQuery = () => queryOptions({ queryKey: ["profile"], queryFn: ({ signal }) => fetchProfile(signal) })

export const sessionsQuery = () =>
  queryOptions({ queryKey: ["sessions"], queryFn: ({ signal }) => fetchSessions(signal) })

export const usersQuery = () => queryOptions({ queryKey: ["users"], queryFn: ({ signal }) => fetchUsers(signal) })

export const apiTokensQuery = () =>
  queryOptions({ queryKey: ["api-tokens"], queryFn: ({ signal }) => fetchTokens(signal) })

export const userTokensQuery = (userID: string) =>
  queryOptions({ queryKey: ["user-tokens", userID], queryFn: ({ signal }) => fetchUserTokens(userID, signal) })

export const twoFactorQuery = () =>
  queryOptions({ queryKey: ["two-factor"], queryFn: ({ signal }) => fetchTwoFactor(signal) })

export const twoFactorPolicyQuery = () =>
  queryOptions({ queryKey: ["two-factor-policy"], queryFn: ({ signal }) => fetchTwoFactorPolicy(signal) })

export const mySSOQuery = () => queryOptions({ queryKey: ["my-sso"], queryFn: ({ signal }) => fetchMySSO(signal) })

export const ssoSettingsQuery = () =>
  queryOptions({ queryKey: ["sso-settings"], queryFn: ({ signal }) => fetchSSOSettings(signal) })

export const auditPagesQuery = (applied: AuditFilters, asOf: number) =>
  infiniteQueryOptions({
    queryKey: ["audit", applied, asOf],
    queryFn: ({ signal, pageParam }) => fetchAudit(applied, asOf, pageParam, signal),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => (last.hasMore ? pages.reduce((n, p) => n + p.entries.length, 0) : undefined),
  })

export const lastAuditChangeQuery = () =>
  queryOptions({ queryKey: ["audit", "last-change"], queryFn: ({ signal }) => fetchLastAuditChange(signal) })

// ---------------------------------------------------------------------------------------------
// Sources, Exporters, storage
// ---------------------------------------------------------------------------------------------

export const sourcesQuery = () =>
  queryOptions({ queryKey: ["sources"], queryFn: ({ signal }) => fetchSources(signal), refetchInterval: 15_000 })

export const exportersQuery = () =>
  queryOptions({ queryKey: ["exporters"], queryFn: ({ signal }) => fetchExporters(signal), refetchInterval: 15_000 })

export const exporterOptionsQuery = () =>
  queryOptions({
    queryKey: ["exporter-options"],
    queryFn: ({ signal }) => fetchExporterOptions(signal),
    refetchInterval: minute,
  })

/**
 * An Exporter's Interfaces. The Needs attention list, the Interfaces section and setup share the
 * cache. While a reprocess runs the section asks every 2 s, and every 5 s in setup.
 */
export const interfacesQuery = (address: string | undefined, o: { setup?: boolean; enabled?: boolean } = {}) =>
  queryOptions({
    queryKey: ["interfaces", address],
    queryFn: ({ signal }) => fetchInterfaces(address!, signal),
    enabled: o.enabled,
    refetchInterval: (q) => (q.state.data?.reprocess?.running ? 2_000 : o.setup ? 5_000 : 30_000),
  })

export const snmpQuery = (address: string) =>
  queryOptions({ queryKey: ["snmp", address], queryFn: ({ signal }) => fetchSNMP(address, signal) })

export const reconciliationQuery = (address: string) =>
  queryOptions({
    queryKey: ["reconciliation", address],
    queryFn: ({ signal }) => fetchReconciliation(address, signal),
    refetchInterval: 5 * minute,
  })

export const snmpDeviceQuery = (id: string) =>
  queryOptions({
    queryKey: ["snmp-device", id],
    queryFn: ({ signal }) => fetchSNMPDevice(id, signal),
    refetchInterval: 30_000,
  })

export const flowStoreQuery = () =>
  queryOptions({ queryKey: roots.flowStore, queryFn: ({ signal }) => fetchFlowStore(signal), refetchInterval: minute })

/** What deleting Flow Data older than so many days would delete. */
export const oldFlowDataQuery = (kinds: FlowKind[], olderThanDays: number | undefined) =>
  queryOptions({
    queryKey: [...roots.flowStore, "old", kinds, olderThanDays],
    queryFn: ({ signal }) => fetchOldFlowData(kinds, olderThanDays!, signal),
    enabled: olderThanDays !== undefined,
    placeholderData: keepPreviousData,
    retry: false,
  })

export const logStoreQuery = (enabled = true) =>
  queryOptions({
    queryKey: roots.logStore,
    queryFn: ({ signal }) => fetchLogStore(signal),
    enabled,
    retry: false,
    staleTime: minute,
    refetchInterval: 30_000,
  })

/** What each Data Source takes of the Log Store. Asks again soon while the server is still measuring. */
export const logStoreSizesQuery = () =>
  queryOptions({
    queryKey: [...roots.logStore, "sizes"],
    queryFn: ({ signal }) => fetchLogStoreSizes(signal),
    retry: false,
    refetchInterval: (q) => (q.state.data?.complete === false ? 2000 : minute),
  })

export const storageQuery = () =>
  queryOptions({
    queryKey: ["storage"],
    queryFn: ({ signal }) => fetchStorage(signal),
    // Progress changes by itself while a store moves.
    refetchInterval: (q) =>
      q.state.data?.stores.some((m) => m.phase === "moving" || m.phase === "paused") ? 2000 : false,
  })

export const geoIPQuery = () =>
  queryOptions({
    queryKey: ["geoip"],
    queryFn: ({ signal }) => fetchGeoIP(signal),
    staleTime: 5 * minute,
    // Follow a download while it runs.
    refetchInterval: (q) => (q.state.data?.downloading ? 2_000 : false),
  })

export const systemLogLevelQuery = () =>
  queryOptions({
    queryKey: ["system-logs", "level"],
    queryFn: ({ signal }) => fetchSystemLogLevel(signal),
    refetchInterval: 15_000,
  })

export const usageNowQuery = () =>
  queryOptions({ queryKey: ["usage-now"], queryFn: ({ signal }) => fetchUsageNow(signal), refetchInterval: 30_000 })

export const routerOSQuery = () =>
  queryOptions({
    queryKey: ["overview-routeros"],
    queryFn: ({ signal }) => fetchRouterOS(signal),
    refetchInterval: 5 * minute,
  })

export const overviewLayoutQuery = () =>
  queryOptions({
    queryKey: ["overview-layout"],
    queryFn: ({ signal }) => fetchOverviewLayout(signal),
    retry: false,
    staleTime: Infinity,
  })

export const gettingStartedQuery = () =>
  queryOptions({
    queryKey: ["getting-started"],
    queryFn: ({ signal }) => fetchGettingStarted(signal),
    retry: false,
    staleTime: Infinity,
  })

// ---------------------------------------------------------------------------------------------
// Hosts, Devices, names
// ---------------------------------------------------------------------------------------------

export const deviceQuery = (mac: string) =>
  queryOptions({
    queryKey: ["device", mac],
    queryFn: ({ signal }) => fetchDevice(mac, signal),
    staleTime: minute,
    refetchInterval: minute,
  })

export const firstSeenQuery = (mac: string) =>
  queryOptions({
    queryKey: ["device-first-seen", mac],
    queryFn: ({ signal }) => fetchFirstSeen(mac, signal),
    refetchInterval: minute,
  })

export const devicesAtQuery = (address: string) =>
  queryOptions({ queryKey: ["devices-at", address], queryFn: ({ signal }) => fetchDevicesAt(address, signal) })

export const deviceLabelsQuery = () =>
  queryOptions({ queryKey: ["device-labels"], queryFn: ({ signal }) => fetchDeviceLabels(signal), staleTime: minute })

export const hostLabelsQuery = () =>
  queryOptions({ queryKey: ["host-labels"], queryFn: ({ signal }) => fetchHostLabels(signal) })

export const classificationHistoryQuery = (address: string) =>
  queryOptions({
    queryKey: ["classification-history", address],
    queryFn: ({ signal }) => fetchClassificationHistory(address, signal),
  })

const none: HostName = { status: "none" }
const loadHost = batcher((keys) => fetchHostNames(keys).then((r) => r.names), none)
const loadRemote = batcher((keys) => fetchReverseDNS(keys).then((r) => r.names as Record<string, HostName>), none)

// "host-names" first, so a Host Label change refreshes these too (useLabelInvalidation).
export const hostNameQuery = (kind: "local" | "remote", address: string) =>
  queryOptions({
    queryKey: ["host-names", kind, address],
    queryFn: () => (kind === "local" ? loadHost : loadRemote)(address),
    enabled: address !== "",
    staleTime: minute,
    refetchInterval: (q) => (q.state.data?.status === "pending" ? 1500 : false),
  })

export const reverseDNSQuery = (addresses: string[]) =>
  queryOptions({
    queryKey: ["reverse-dns", addresses.join(",")],
    queryFn: ({ signal }) => fetchReverseDNS(addresses, signal),
    enabled: addresses.length > 0,
    staleTime: 5 * minute,
    // not dimmed: names for rows that draw themselves
    placeholderData: keepPreviousData,
    refetchInterval: (q) =>
      Object.values(q.state.data?.names ?? {}).some((n) => n.status === "pending") ? 1500 : false,
  })

export const serviceNamesQuery = (keys: string[]) =>
  queryOptions({
    queryKey: ["service-names", keys.join(",")],
    queryFn: ({ signal }) => lookupServiceNames(keys, signal),
    enabled: keys.length > 0,
    staleTime: 5 * minute,
    // not dimmed: names for rows that draw themselves
    placeholderData: keepPreviousData,
  })

export const userServiceNamesQuery = () =>
  queryOptions({ queryKey: ["user-service-names"], queryFn: ({ signal }) => fetchServiceNames(signal) })

export const remoteNamesQuery = (ip: string) =>
  queryOptions({
    queryKey: ["remote-names", ip],
    queryFn: ({ signal }) => fetchRemoteNames(ip, signal),
    refetchInterval: minute,
  })

export const rdapQuery = (ip: string) =>
  queryOptions({
    queryKey: ["rdap", ip],
    queryFn: ({ signal }) => fetchRDAP(ip, signal),
    staleTime: 60 * minute,
    retry: false,
  })

export const flowQuery = (id: string | null | undefined) =>
  queryOptions({
    queryKey: ["flow", id],
    queryFn: ({ signal }) => fetchFlow(id!, signal),
    enabled: !!id,
    staleTime: Infinity,
    retry: false,
  })

export const searchQuery = (text: string) =>
  queryOptions({
    queryKey: ["search", text],
    queryFn: ({ signal }) => fetchSearch(text, signal),
    enabled: text !== "",
    staleTime: 10_000,
    // not dimmed: the list under the search box is replaced as you type
    placeholderData: keepPreviousData,
  })

// ---------------------------------------------------------------------------------------------
// Logs
// ---------------------------------------------------------------------------------------------

export const flowLogCountQuery = (
  localHost: string | undefined,
  start: string,
  end: string,
  query: URLSearchParams | undefined,
  enabled: boolean,
) =>
  queryOptions({
    queryKey: ["log-count", "flow", localHost, start, end],
    queryFn: ({ signal }) => fetchLogCount(query!, signal),
    enabled: enabled && !!query,
    staleTime: minute,
    retry: false,
  })

export const logRuleFacetsQuery = (api: LogApi) =>
  queryOptions({
    queryKey: ["rule-form-log-facets"],
    queryFn: ({ signal }) =>
      fetchLogFacets(
        api,
        new URLSearchParams({
          from: new Date(Date.now() - 7 * 24 * 3600_000).toISOString(),
          to: new Date().toISOString(),
        }),
        signal,
      ),
    staleTime: minute,
  })

export const logSessionQuery = (api: LogApi, spanId: string) =>
  queryOptions({
    queryKey: [api.base, "session", spanId],
    queryFn: ({ signal }) => fetchLogSession(api, spanId, signal),
    enabled: !!spanId,
    retry: false,
  })

// ---------------------------------------------------------------------------------------------
// Notifications
// ---------------------------------------------------------------------------------------------

export const notificationRulesQuery = (enabled = true) =>
  queryOptions({
    queryKey: ["notification-rules"],
    queryFn: ({ signal }) => fetchNotificationRules(signal),
    enabled,
    staleTime: minute,
  })

export const notificationChannelsQuery = () =>
  queryOptions({
    queryKey: ["notification-channels"],
    queryFn: ({ signal }) => sharedChannels.list(signal),
    refetchInterval: minute,
  })

export const channelKindsQuery = () =>
  queryOptions({
    queryKey: ["notification-kinds"],
    queryFn: ({ signal }) => fetchChannelKinds(signal),
    staleTime: Infinity,
  })

export const notificationReportsQuery = (enabled = true) =>
  queryOptions({
    queryKey: ["notification-reports"],
    queryFn: ({ signal }) => fetchReports(signal),
    enabled,
    refetchInterval: 30_000,
  })

export const reportSectionsQuery = () =>
  queryOptions({
    queryKey: ["report-sections"],
    queryFn: ({ signal }) => fetchReportSections(signal),
    staleTime: Infinity,
  })

export const notificationUsersQuery = () =>
  queryOptions({ queryKey: ["notification-users"], queryFn: ({ signal }) => fetchNotificationUsers(signal) })

export const ruleTemplatesQuery = () =>
  queryOptions({
    queryKey: ["notification-templates"],
    queryFn: ({ signal }) => fetchRuleTemplates(signal),
    staleTime: Infinity,
  })

export const notificationMutesQuery = () =>
  queryOptions({
    queryKey: ["notification-mutes"],
    queryFn: ({ signal }) => fetchNotificationMutes(signal),
    refetchInterval: minute,
  })

/** The last day's Events, counted by the server: what repeats, and each Channel's latest message. */
export const eventDigestQuery = (enabled = true) =>
  queryOptions({
    queryKey: ["notification-events", "attention"],
    queryFn: ({ signal }) => fetchEventDigest(signal),
    enabled,
    refetchInterval: 30_000,
  })

/** One user's own notification settings: `myNotifications` for the signed-in user, or another user's by an admin. */
export const userNotificationsQuery = (api: UserNotificationsApi) =>
  queryOptions({
    queryKey: api.base === myNotifications.base ? ["my-notifications"] : ["user-notifications", api.base],
    queryFn: ({ signal }) => api.fetch(signal),
  })

export const userEmailChannelQuery = () =>
  queryOptions({ queryKey: ["user-email-channel"], queryFn: ({ signal }) => fetchUserEmailChannel(signal) })

export const messagePreviewQuery = (
  rule: NotificationRule,
  kind: string,
  text: { title: string; body: string },
  override: Parameters<typeof previewMessage>[1],
) =>
  queryOptions({
    queryKey: ["message-preview", rule.id, kind, text.title, text.body],
    queryFn: ({ signal }) => previewMessage(rule.id, override, signal),
    // not dimmed: the preview fades itself while it loads
    placeholderData: keepPreviousData,
    retry: false,
  })

export const ruleFormDevicesQuery = () =>
  queryOptions({
    queryKey: ["rule-form-devices"],
    queryFn: ({ signal }) =>
      fetchTop("devices", { from: new Date(Date.now() - 30 * 24 * 3600_000), to: new Date() }, signal, 200),
    staleTime: minute,
  })
