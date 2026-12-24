import { diagnosisOf } from "@/lib/diagnosis"

export type Health = {
  status: "ok"
  version: string
}

/**
 * An API error carries the HTTP status and the server's message. `reported` is true when the
 * message is Flowmon's own (a JSON `error`); a proxy's error page or a bare status text is not.
 */
export class ApiError extends Error {
  status: number
  reported: boolean
  constructor(status: number, message: string, reported = false) {
    super(message)
    this.status = status
    this.reported = reported
  }
}

/** The browser got no answer at all: offline, refused, reset or timed out. Flowmon (or a proxy) never replied. */
export class NetworkError extends Error {
  constructor(cause: unknown) {
    super(cause instanceof Error ? cause.message : "no connection")
    this.name = "NetworkError"
    this.cause = cause
  }
}

/** The request was made for a user who is no longer signed in here, so its answer is dropped. */
export class UserGone extends Error {}

// Counts the users who left. A request made before the last of them left answers with `UserGone`.
let left = 0

/** The user is gone: what they asked for and is still under way reaches nobody. The server still does it. */
export function dropRequestsUnderWay() {
  left++
}

/** `fetch`, where a request that never gets an answer is a `NetworkError`, so nothing else reads as an outage. */
export async function request(input: string, init?: RequestInit): Promise<Response> {
  const before = left
  try {
    const response = await fetch(input, init)
    if (left !== before) throw new UserGone()
    return response
  } catch (e) {
    if (left !== before) throw new UserGone()
    // A cancelled request rejects with an AbortError, which is not an outage. A TypeError is fetch's "no connection".
    if (e instanceof TypeError) throw new NetworkError(e)
    throw e
  }
}

/** The error a failed response stands for. */
export async function apiError(path: string, response: Response): Promise<ApiError> {
  let message = `${response.status} ${response.statusText}`
  let reported = false
  try {
    const body = (await response.json()) as { error?: string }
    if (body.error) {
      message = body.error
      reported = true
    }
  } catch {
    // not JSON: keep the status text
  }
  return new ApiError(response.status, message || path, reported)
}

async function parse<T>(path: string, response: Response): Promise<T> {
  const before = left
  const body: unknown = response.ok ? await response.json() : await apiError(path, response)
  if (left !== before) throw new UserGone()
  if (body instanceof ApiError) throw body
  return body as T
}

export async function getJSON<T>(path: string, signal?: AbortSignal): Promise<T> {
  return parse<T>(path, await request(path, { signal }))
}

export async function postJSON<T>(path: string, body: unknown, signal?: AbortSignal): Promise<T> {
  return parse<T>(
    path,
    await request(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), signal }),
  )
}

export async function deleteJSON<T>(path: string): Promise<T> {
  return parse<T>(path, await request(path, { method: "DELETE" }))
}

export function fetchHealth(signal?: AbortSignal) {
  return getJSON<Health>("/api/health", signal)
}

export type Severity = "warning" | "info"

export type Finding = {
  severity: Severity
  code: string
  message: string
}

export type DeviationStatus = {
  kind: string
  count: number
  lastDetail: string
  lastSeen: string
}

export type FieldStatus = {
  enterprise: number
  id: number
  name: string
  /** IANA abstract data type; empty for enterprise and unknown elements. */
  type: string
  length: number
  variable: boolean
  scope: boolean
}

export type TemplateStatus = {
  /** Which protocol defined it. */
  protocol: "ipfix" | "netflow9" | "netflow5"
  observationDomain: number
  id: number
  options: boolean
  scopeFieldCount: number
  firstSeen: string
  lastSeen: string
  fields: FieldStatus[]
  findings: Finding[]
}

export type TimingStatus = {
  samples: number
  /** Median of (received − export time): positive when the Exporter's clock is behind. */
  clockOffsetSeconds: number
  /** Median of (export time − flow end). */
  exportLagSeconds: number
  /** How long after a bucket ends this Exporter's data may still change. */
  watermarkSeconds: number
  lateFlows: number
  /** Flows dropped for being dated more than 14 hours ahead of Flowmon's clock. */
  futureFlows: number
  flows: number
  estimatedTimeFlows: number
  findings: Finding[]
}

export type Approval = "pending" | "approved" | "ignored"

export type ExporterStatus = {
  address: string
  approval: Approval
  /** False for an approved Exporter that hasn't sent anything since Flowmon started. */
  seen: boolean
  name: string
  role: string
  /** Empty until the Exporter is approved. */
  classificationMode: ClassificationMode | ""
  pendingDroppedRecords: number
  ignoredDatagrams: number
  lastSource: string
  firstSeen: string
  lastSeen: string
  datagrams: number
  bytes: number
  messages: number
  records: number
  observationDomains: number[] | null
  deviations: DeviationStatus[]
  /** Up to a limit, lowest Observation Domain and ID first; templateCount is how many it holds. */
  templates: TemplateStatus[]
  templateCount: number
  findings: Finding[]
  timing: TimingStatus | null
  /** Whether its Flows are sampled; null before any arrived. */
  sampling: SamplingStatus | null
  /** The rate set by hand, for an Exporter that samples without saying so; 0 for none. */
  samplingRate: number
  subnets: string[] | null
  multiplePoints: boolean
  /** How its Flows were counted since Flowmon started; null before any arrived. */
  counting: { flows: number; uncounted: number; duplicatesRemoved: number } | null
}

export type SamplingStatus = {
  /** What the newest Flow's Exporter announced: N for 1 in N, 1 for every packet, 0 for nothing. */
  announcedRate: number
  flows: number
  /** Flows scaled up since Flowmon started, and the rate the newest was scaled by (0: not). */
  sampledFlows: number
  lastRate: number
}

export const setSamplingRate = (address: string, samplingRate: number) =>
  putJSON<unknown>(`/api/exporters/${encodeURIComponent(address)}/sampling`, { samplingRate })

export type ListenerStatus = {
  address: string
  requestedBuffer: number
  /** What the kernel granted; 0 when unknown. */
  grantedBuffer: number
  kernelDrops: number
  /** False where the kernel can't report drops. */
  dropsCounted: boolean
  datagrams: number
}

export type PipelineStats = {
  written: number
  /** Flows that didn't fit in the write queue. */
  dropped: number
  late: number
  /** Flows dated more than 14 hours ahead of when they arrived. */
  future: number
  writeErrors: number
  /** Flows in the batches counted by writeErrors. */
  discarded: number
  noAddresses: number
  optionsRecords: number
  /** NAT session events (RouterOS sends them): not traffic, not Flows. */
  natEvents: number
  queued: number
  queueCapacity: number
  lastWrite?: string
}

export type CollectorStatus = {
  /** When it was read, by the server's clock, as every other time in it is. */
  now: string
  listeners: ListenerStatus[]
  started: string
  lastAccepted?: string
  lastAcceptedFrom?: string
  pipeline?: PipelineStats
  droppedOverExporterLimit: number
  maxExporters: number
  droppedOverPendingLimit: number
  maxPending: number
  droppedNewExporterRate: number
  exporters: ExporterStatus[]
}

export function fetchExporters(signal?: AbortSignal) {
  return getJSON<CollectorStatus>("/api/exporters", signal)
}

export type BandwidthPoint = {
  t: string
  inboundBps: number
  outboundBps: number
  internalBps: number
  /** The part of the three that was scaled up from sampled Flows. */
  estimatedBps?: number
}

export type Source = "raw" | "minute" | "hour"

export type BandwidthResult = {
  from: string
  to: string
  stepSeconds: number
  source: Source
  points: BandwidthPoint[]
  estimatedBytes: number
}

/** Query results carry the time after which data may still change (the Watermark). */
export type ClassificationChange = { exporter: string; t: string; description: string }

export const fetchClassificationHistory = (address: string, signal?: AbortSignal) =>
  getJSON<{ changes: ClassificationChange[] }>(`/api/exporters/${encodeURIComponent(address)}/classification-changes`, signal)

/** Removes a recorded change and its chart marker; the Flows keep their classification. */
export async function deleteClassificationChange(address: string, t: string) {
  const path = `/api/exporters/${encodeURIComponent(address)}/classification-changes?t=${encodeURIComponent(t)}`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

export type WithIncomplete<T> = {
  result: T
  incompleteFrom: string
  /** When an Exporter's classification changed (bandwidth only). */
  changes?: ClassificationChange[]
  /** A Device's addresses that others had too, when the answer counts by address (Remote IP lists only). */
  sharedAddresses?: SharedAddress[]
}

/** An address of a Device that other Devices had in the same time range. */
export type SharedAddress = { address: string; devices: string[] }

type RangeParams = { from: Date; to: Date; exporter?: string }

function rangeParams(range: RangeParams) {
  const params = new URLSearchParams({ from: range.from.toISOString(), to: range.to.toISOString() })
  if (range.exporter) params.set("exporter", range.exporter)
  return params
}

export function fetchBandwidth(range: RangeParams, signal?: AbortSignal) {
  return getJSON<WithIncomplete<BandwidthResult>>(`/api/overview/bandwidth?${rangeParams(range)}`, signal)
}

export type TopDimension = "hosts" | "devices" | "remotes" | "protocols" | "ports" | "countries" | "asns"

export type TopItem = {
  /** A Local Host's address, or a Host Label's prefix whose addresses count as one. */
  host?: string
  /** How many addresses a Host Label's prefix row merges. */
  addresses?: number
  /** A Device's last minute or hour with traffic in the range (the devices list). */
  lastSeen?: string
  remoteIp?: string
  localIsExporterHost?: boolean
  protocol: number
  servicePort: number
  /** ISO alpha-2; empty for traffic whose Remote IP had no GeoIP data. */
  country?: string
  /** 0 or absent for traffic whose Remote IP had no GeoIP data. */
  asn?: number
  asnOrg?: string
  receivedBytes: number
  sentBytes: number
  internalBytes: number
  totalBytes: number
  flows?: number
  /** The part of the bytes scaled up from sampled Flows: an estimate. */
  estimatedBytes?: number
  /** A Device's MAC address ("devices"); host is then the address it used last. */
  mac?: string
  /** The Device's maker, from the IEEE registry. */
  vendor?: string
  /** The MAC is randomized: it may change, and has no vendor. */
  privateMac?: boolean
}

export type TopResult = {
  from: string
  to: string
  /** "day" only for Remote IPs, from their daily lists. */
  source: Source | "day"
  items: TopItem[]
  totalBytes: number
  estimatedBytes: number
  /** Set when the list came from the Top Remote IPs lists (see Coverage). */
  approximate?: boolean
  /** How many values had traffic, listed or not; a lower bound when approximate. */
  count: number
}

export function fetchTop(
  dimension: TopDimension,
  range: RangeParams,
  signal?: AbortSignal,
  limit?: number,
  opts: { /** Only traffic with a Remote IP counts, so LAN-to-LAN traffic doesn't rank hosts. */ internet?: boolean } = {},
) {
  const params = rangeParams(range)
  params.set("dimension", dimension)
  if (limit) params.set("limit", String(limit))
  if (opts.internet) params.set("internet", "true")
  return getJSON<WithIncomplete<TopResult>>(`/api/overview/top?${params}`, signal)
}

/** One Registrable Domain's traffic; registrable is "" for traffic no Local Host looked up. */
export type DomainItem = {
  registrable: string
  receivedBytes: number
  sentBytes: number
  totalBytes: number
  flows: number
  localHosts: number
  devices: number
}

export type DomainResult = {
  from: string
  to: string
  source: Source
  items: DomainItem[]
  totalBytes: number
  count: number
  /** How far domain totals are counted: they run a few minutes behind. */
  countedThrough?: string
  /** The first minute counted: traffic from before has no domain. */
  since?: string
}

/** The busiest Registrable Domains, for the whole network or one Local Host. */
export function fetchDomains(range: RangeParams, opts: { host?: string; limit?: number }, signal?: AbortSignal) {
  const params = rangeParams(range)
  if (opts.host) params.set("host", opts.host)
  if (opts.limit) params.set("limit", String(opts.limit))
  return getJSON<{ result: DomainResult; dnsSources: number }>(`/api/domains?${params}`, signal)
}

export type RemoteName = { name: string; lookups: number; clients: number; last: string }

/** The names a Remote IP was looked up as, in the last `days` days. */
export function fetchRemoteNames(ip: string, signal?: AbortSignal) {
  return getJSON<{ names: RemoteName[]; days: number }>(`/api/remote-ips/${encodeURIComponent(ip)}/names`, signal)
}

export type ExporterOption = { address: string; name: string }

export function fetchExporterOptions(signal?: AbortSignal) {
  return getJSON<ExporterOption[]>("/api/exporters/options", signal)
}

export type ClassificationMode = "address" | "interface"

export type ExporterRole = "edge" | "internal"

/** How an Exporter's Flows are counted across Exporters. */
export type Counting = {
  role: ExporterRole
  /** An Internal Exporter's LAN subnets: only Flows between two hosts in one of them count. */
  subnets: string[]
  /** It sees the same traffic at several points, so duplicates are removed. */
  multiplePoints: boolean
}

export type ApprovalRequest = Counting & { name: string; classificationMode: ClassificationMode }

export const setCounting = (address: string, counting: Counting) =>
  putJSON<unknown>(`/api/exporters/${encodeURIComponent(address)}/counting`, counting)

export const approveExporter = (address: string, req: ApprovalRequest) =>
  postJSON<unknown>(`/api/exporters/${encodeURIComponent(address)}/approve`, req)

export const ignoreExporter = (address: string) =>
  postJSON<unknown>(`/api/exporters/${encodeURIComponent(address)}/ignore`, {})

/** Takes an ignored Exporter back with the name and settings it had. */
export const receiveExporter = (address: string) =>
  postJSON<unknown>(`/api/exporters/${encodeURIComponent(address)}/receive`, {})

export async function forgetExporter(address: string) {
  const response = await request(`/api/exporters/${encodeURIComponent(address)}`, { method: "DELETE" })
  if (!response.ok) throw new ApiError(response.status, "couldn't forget the Exporter")
}

export type InterfaceRole = "" | "wan" | "lan" | "tunnel"

export type InterfaceView = {
  index: number
  name: string
  source: string
  role: InterfaceRole
  suggestedWan: boolean
  flowsIn: number
  flowsOut: number
  bytesIn: number
  bytesOut: number
  remoteIn: number
}

export type InterfaceChange = {
  index: number
  oldName: string
  newName: string
  source: string
  at: string
  conflict: boolean
}

export type ReprocessStatus = {
  running: boolean
  exporter?: string
  from?: string
  startedAt?: string
  finishedAt?: string
  daysDone: number
  flows: number
  error?: string
}

export type InterfacesResponse = {
  classificationMode: ClassificationMode
  hasInterfaceNumbers: boolean
  interfaces: InterfaceView[]
  changes: InterfaceChange[]
  reprocess: ReprocessStatus
  reprocessFrom: string
}

const exporterPath = (address: string) => `/api/exporters/${encodeURIComponent(address)}`

export function fetchInterfaces(address: string, signal?: AbortSignal) {
  return getJSON<InterfacesResponse>(`${exporterPath(address)}/interfaces`, signal)
}

export async function putJSON<T>(path: string, body: unknown): Promise<T> {
  return parse<T>(
    path,
    await request(path, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }),
  )
}

export const setInterfaceName = (address: string, index: number, name: string) =>
  putJSON<InterfacesResponse>(`${exporterPath(address)}/interfaces/${index}`, { name })

export const setClassification = (
  address: string,
  classificationMode: ClassificationMode,
  /** Roles by Interface number: the server puts one on the Interface's name once it has one. */
  indexRoles: Record<number, InterfaceRole>,
) => putJSON<InterfacesResponse>(`${exporterPath(address)}/classification`, { classificationMode, indexRoles })

export const startReprocess = (address: string) => postJSON<ReprocessStatus>(`${exporterPath(address)}/reprocess`, {})

/** The SNMP Data Source that polls an Exporter, if any. */
export type SNMPView = {
  source: { id: string; name: string; enabled: boolean; health: SourceHealth } | null
}

export async function fetchSNMP(address: string, signal?: AbortSignal): Promise<SNMPView> {
  const view = await getJSON<{ source: WithHealthWire<NonNullable<SNMPView["source"]>> | null }>(`${exporterPath(address)}/snmp`, signal)
  return { source: view.source && withHealth(view.source) }
}

export type ReconDirection = { interfaceBytes: number; flowBytes: number; gap: number | null }

export type ReconInterface = {
  name: string
  index: number
  warning: boolean
  hours: { hour: string; complete: boolean; in: ReconDirection; out: ReconDirection }[]
}

export type Reconciliation = {
  overheadBytes: number
  enabled: boolean
  interfaces: ReconInterface[]
  thresholds: { gap: number; sustainedHours: number; minBytesPerHour: number }
}

export const fetchReconciliation = (address: string, signal?: AbortSignal) =>
  getJSON<Reconciliation>(`${exporterPath(address)}/reconciliation`, signal)

export type GeoIPSource = "file" | "maxmind" | "dbip"

export type GeoIPDatabase = {
  kind: "country" | "asn"
  /** Absent when no database is loaded for this kind. */
  source?: GeoIPSource
  type?: string
  path?: string
  builtAt?: string
  updatedAt?: string
  lastAttempt?: string
  error?: string
}

export type GeoIPStatus = {
  downloadsEnabled: boolean
  maxMindConfigured: boolean
  /** Shown; the license key never is. */
  maxMindAccountId?: string
  /** Why a stored MaxMind account isn't used. */
  maxMindWarning?: string
  /** Settings set by environment variable, which can't be changed here. */
  locks: { download: boolean; maxMind: boolean }
  /** A refresh is checking for or downloading databases now. */
  downloading: boolean
  dir: string
  databases: GeoIPDatabase[]
  warnings: string[]
}

export function fetchGeoIP(signal?: AbortSignal) {
  return getJSON<GeoIPStatus>("/api/geoip", signal)
}

/** A change to the GeoIP settings. An empty license key keeps the saved one; an empty account ID removes the account. */
export type GeoIPUpdate = { download?: boolean; maxMindAccountId?: string; maxMindLicenseKey?: string }

export const saveGeoIP = (u: GeoIPUpdate) => putJSON<GeoIPStatus>("/api/geoip", u)

/** Retries failed downloads now instead of in a few hours. */
export const retryGeoIP = () => postJSON<GeoIPStatus>("/api/geoip/refresh", {})

/** Where an answer about Remote IPs came from, and what it can't include. */
export type Coverage = {
  /** The time really counted: whole hours or days when lists were used, so it can be wider than the range asked for. */
  from: string
  to: string
  /** raw is exact; hour and day are the Top Remote IPs lists. */
  source: "raw" | "hour" | "day"
  approximate: boolean
  /** Start of the oldest raw Flows still kept. */
  rawFrom?: string
  /** Start of the oldest list of the granularity used. */
  listsFrom?: string
}

export type RemoteItem = {
  remoteIp: string
  country?: string
  asn?: number
  asnOrg?: string
  receivedBytes: number
  sentBytes: number
  totalBytes: number
  flows: number
  localHosts: number
  /** The part of the bytes scaled up from sampled Flows: an estimate. */
  estimatedBytes?: number
}

export type RemoteResult = Coverage & {
  items: RemoteItem[]
  totalBytes: number
  otherBytes: number
  estimatedBytes: number
}

export type RemoteHost = {
  host: string
  localIsExporterHost?: boolean
  receivedBytes: number
  sentBytes: number
  totalBytes: number
  flows: number
  /** The part of the bytes scaled up from sampled Flows: an estimate. */
  estimatedBytes?: number
}

export type GeoInfo = { country?: string; asn?: number; asnOrg?: string }

export type RemoteDetail = Coverage &
  GeoInfo & {
    remoteIp: string
    receivedBytes: number
    sentBytes: number
    flows: number
    estimatedBytes: number
    localHosts: RemoteHost[]
    /** What today's GeoIP databases say. */
    current?: GeoInfo
  }

/** "uncounted": an Internal Exporter's routed Flow, which an Edge Exporter counts instead. */
export type Direction = "inbound" | "outbound" | "internal" | "transit" | "uncounted"

export type FlowItem = {
  /** Finds the Flow again for its detail view. */
  id: string
  exporter: string
  start: string
  end: string
  direction: Direction
  src: string
  dst: string
  srcPort: number
  dstPort: number
  /** Absent for transit Flows. */
  localHost?: string
  localIsExporterHost?: boolean
  localPort: number
  peer?: string
  peerPort: number
  protocol: number
  /** Whichever of the two ports identifies the service. */
  servicePort: number
  bytes: number
  packets: number
  /** N when the Exporter sampled 1 in N packets: bytes and packets are then estimates, scaled up by N. */
  samplingRate?: number
  country?: string
  asn?: number
  asnOrg?: string
  /** The name the Local Host looked up for the Remote IP (Domain Attribution), if known. */
  domain?: string
}

export type FlowPage = {
  items: FlowItem[]
  total: number
  rawFrom?: string
  /** What a Host Name in the Local Host filter matched: the Local Hosts with their names. */
  hostMatch?: { name: string; hosts: { host: string; name: string }[] }
}

export type FieldView = {
  enterprise?: number
  id: number
  name: string
  /** IANA defines the field, so value is decoded by its type. */
  known: boolean
  type?: string
  value: string
  raw: string
  error?: string
}

export type FlowDetail = FlowItem & {
  observationDomain: number
  received: string
  exportTime: string
  timeEstimated: boolean
  postNatSrc?: string
  postNatDst?: string
  postNatSrcPort?: number
  postNatDstPort?: number
  ingressInterface: number
  egressInterface: number
  fields: FieldView[]
  fieldsError?: string
  /** One direction of an RFC 5103 biflow record, which is stored as two Flows. */
  biflow?: "forward" | "reverse"
}

export type FlowSort = "end" | "start" | "bytes" | "packets" | "duration"

/** Flow Explorer filters, as the API and the page URL name them. */
export type FlowFilters = {
  host?: string
  remote?: string
  asn?: string
  country?: string
  protocol?: string
  port?: string
  /** A name, keeping Flows to it and its subdomains; "-" keeps Flows with no DNS lookup. */
  domain?: string
  /** A Device's MAC: Flows of its Local Host, or Internal Peer. */
  device?: string
  /** Comma-separated Directions. */
  direction?: string
}

export function fetchFlows(
  range: RangeParams,
  filters: FlowFilters,
  page: { sort: FlowSort; asc: boolean; limit: number; offset: number },
  signal?: AbortSignal,
) {
  const params = rangeParams(range)
  for (const [k, v] of Object.entries(filters)) if (v) params.set(k, v)
  params.set("sort", page.sort)
  params.set("order", page.asc ? "asc" : "desc")
  params.set("limit", String(page.limit))
  params.set("offset", String(page.offset))
  return getJSON<FlowPage>(`/api/flows?${params}`, signal)
}

/** What the Flow Explorer sums Flows by. */
export type FlowGroupBy = "host" | "peer" | "service" | "exporter"

/** The sums of one group's Flows. An Internal Flow counts under both of its ends. */
export type FlowGroup = {
  /** The Local Host, Peer or Exporter; empty for Flows without one, and by Service. */
  key: string
  /** The Peer is a Local Host: the other end of Internal Flows. */
  internal?: boolean
  protocol: number
  servicePort: number
  flows: number
  bytes: number
  packets: number
}

export type FlowGroupPage = {
  groups: FlowGroup[]
  /** How many groups there are: more than `groups` when capped. */
  total: number
  rawFrom?: string
  /** Set when by=peer counted only the last 7 days of a longer range: from here. */
  cappedFrom?: string
  hostMatch?: FlowPage["hostMatch"]
}

/** The groups with the most bytes among the Flows the filters match. */
export function fetchFlowGroups(range: RangeParams, filters: FlowFilters, by: FlowGroupBy, signal?: AbortSignal) {
  const params = rangeParams(range)
  for (const [k, v] of Object.entries(filters)) if (v) params.set(k, v)
  params.set("by", by)
  return getJSON<FlowGroupPage>(`/api/flows/groups?${params}`, signal)
}

export function fetchFlow(id: string, signal?: AbortSignal) {
  return getJSON<FlowDetail>(`/api/flows/${encodeURIComponent(id)}`, signal)
}

/** What the server ranks Remote IPs by: the list holds the top ones by it. */
export type RemoteSort = "total" | "received" | "sent" | "flows" | "hosts"

export function fetchRemoteIPs(range: RangeParams, sort: RemoteSort, asc: boolean, signal?: AbortSignal) {
  const params = rangeParams(range)
  params.set("sort", sort)
  if (asc) params.set("order", "asc")
  params.set("limit", "100")
  return getJSON<WithIncomplete<RemoteResult>>(`/api/remote-ips?${params}`, signal)
}

export function fetchRemoteIP(ip: string, range: RangeParams, signal?: AbortSignal) {
  return getJSON<WithIncomplete<RemoteDetail>>(`/api/remote-ips/${encodeURIComponent(ip)}?${rangeParams(range)}`, signal)
}


export type ReverseDNSName = {
  name?: string
  /** pending until the background queue gets to it; failed is retried later. */
  status: "resolved" | "none" | "pending" | "failed"
}

export function fetchReverseDNS(ips: string[], signal?: AbortSignal) {
  const params = new URLSearchParams()
  for (const ip of ips) params.append("ip", ip)
  return getJSON<{ names: Record<string, ReverseDNSName> }>(`/api/reverse-dns?${params}`, signal)
}

export type Registration = {
  handle?: string
  name?: string
  type?: string
  country?: string
  cidrs: string[]
  start?: string
  end?: string
  organisation?: string
  abuseEmail?: string
  registered?: string
  lastChanged?: string
  server?: string
}

export type RDAPResult = {
  status: "found" | "not-found"
  registration?: Registration
  fetchedAt: string
}

export function fetchRDAP(ip: string, signal?: AbortSignal) {
  return getJSON<RDAPResult>(`/api/remote-ips/${encodeURIComponent(ip)}/rdap`, signal)
}

export type HostLabel = { id: string; prefix: string; name: string; createdAt: string; updatedAt: string }

export function fetchHostLabels(signal?: AbortSignal) {
  return getJSON<{ labels: HostLabel[] }>("/api/host-labels", signal)
}

export const createHostLabel = (label: { prefix: string; name: string }) => postJSON<HostLabel>("/api/host-labels", label)

export const updateHostLabel = (id: string, label: { prefix: string; name: string }) =>
  putJSON<HostLabel>(`/api/host-labels/${encodeURIComponent(id)}`, label)

export async function deleteHostLabel(id: string) {
  const path = `/api/host-labels/${encodeURIComponent(id)}`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

/** A Device as a Log Line or a Host Name refers to it. */
export type DeviceRef = { mac: string; label?: string; vendor?: string }

export type HostName = {
  name?: string
  /** label wins over dns; absent when there is no name. */
  source?: "label" | "dns"
  status: ReverseDNSName["status"]
  /** The Host Label that named it, which may be on a wider prefix. */
  label?: { id: string; prefix: string; name: string }
  /** For an address: the Device that used it last. */
  device?: DeviceRef
}

export function fetchHostNames(hosts: string[], signal?: AbortSignal) {
  const params = new URLSearchParams()
  for (const h of hosts) params.append("host", h)
  return getJSON<{ names: Record<string, HostName> }>(`/api/host-names?${params}`, signal)
}

export type HostItem = {
  protocol?: number
  servicePort?: number
  host?: string
  addresses?: number
  country?: string
  asn?: number
  asnOrg?: string
  receivedBytes: number
  sentBytes: number
  totalBytes: number
  flows: number
  /** The part of the bytes scaled up from sampled Flows: an estimate. */
  estimatedBytes?: number
}

export type HostSummary = {
  from: string
  to: string
  source: Source
  addresses: { address: string; receivedBytes: number; sentBytes: number; totalBytes: number }[]
  localIsExporterHost?: boolean
  receivedBytes: number
  sentBytes: number
  remoteBytes: number
  internalBytes: number
  flows: number
  estimatedBytes: number
  ports: HostItem[]
  countries: HostItem[]
  asns: HostItem[]
}

export type HostTraffic = {
  from: string
  to: string
  stepSeconds: number
  source: Source
  points: { t: string; receivedBps: number; sentBps: number; estimatedBps?: number }[]
  estimatedBytes: number
}

function hostParams(host: string, range: RangeParams) {
  const params = rangeParams(range)
  params.set("host", host)
  return params
}

export function fetchHostSummary(host: string, range: RangeParams, signal?: AbortSignal) {
  return getJSON<WithIncomplete<HostSummary>>(`/api/local-hosts/summary?${hostParams(host, range)}`, signal)
}

export function fetchHostTraffic(host: string, range: RangeParams, signal?: AbortSignal) {
  return getJSON<WithIncomplete<HostTraffic>>(`/api/local-hosts/traffic?${hostParams(host, range)}`, signal)
}

/** One Peer of a Local Host or Device over one service: the Talked to table's row. */
export type PeerRow = {
  peer: string
  kind: "remote" | "local"
  /** 0 and 0 for a row from the summaries, which have no service per Peer. */
  protocol: number
  servicePort: number
  /** How many addresses a Host Label's prefix stands for, when the Peer is one. */
  addresses?: number
  country?: string
  receivedBytes: number
  sentBytes: number
  totalBytes: number
  flows: number
  estimatedBytes?: number
}

export type HostPeers = {
  /** The time counted: whole hours or days when it isn't exact. */
  from: string
  to: string
  /** Which lists answered when it isn't exact. */
  source?: "hour" | "day"
  /** False when raw Flows can't answer: Peers come from the summaries, without services. */
  exact: boolean
  /** Why it isn't exact: the range is longer than a day, or starts before the raw Flows kept. */
  reason?: "range" | "retention"
  /** There were more rows than it returns. */
  truncated?: boolean
  items: PeerRow[]
}

export function fetchHostPeers(host: string, range: RangeParams, signal?: AbortSignal) {
  return getJSON<WithIncomplete<HostPeers>>(`/api/local-hosts/peers?${hostParams(host, range)}`, signal)
}

/** A name the user gave a Service Port; protocol 0 names it for every protocol. */
export type UserServiceName = {
  protocol: number
  port: number
  name: string
  updatedAt: string
  /** What the IANA registry calls the port. */
  ianaName?: string
}

export type ServiceName = { name?: string; description?: string; source?: "user" | "iana" }

export function fetchServiceNames(signal?: AbortSignal) {
  return getJSON<{ names: UserServiceName[] }>("/api/service-names", signal)
}

/** Service Names for "protocol/port" keys. */
export function lookupServiceNames(keys: string[], signal?: AbortSignal) {
  const params = new URLSearchParams()
  for (const k of keys) params.append("port", k)
  return getJSON<{ names: Record<string, ServiceName> }>(`/api/service-names/lookup?${params}`, signal)
}

export const setServiceName = (protocol: number, port: number, name: string) =>
  putJSON<UserServiceName>(`/api/service-names/${protocol}/${port}`, { name })

export async function deleteServiceName(protocol: number, port: number) {
  const path = `/api/service-names/${protocol}/${port}`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

/** How the App Store's database is named in the UI. */
export const appStoreNames = { sqlite: "SQLite (built in)", postgres: "PostgreSQL" } as const

export type AppStoreStatus = {
  configured: boolean
  available: boolean
  since?: string
  error?: string
  driver?: "sqlite" | "postgres"
  /** The SQLite path or the Postgres URL and schema, without the password. */
  location?: string
}

export type CollectionStatus = {
  approvedExporters: number
  lastFlow?: string
  lastFlowFrom?: string
  /** Approved Exporters exist but no Flows arrived for warnAfterSeconds. */
  quiet: boolean
  warnAfterSeconds: number
}

/** The Flow Store's engine, and (with FLOWMON_FLOW_STORE_MAX_GB) its cap. */
export type FlowStoreCapStatus = {
  engine: string
  usedBytes: number
  maxBytes: number
  overCap: boolean
  /** The engine Flow Data is being moved to, while it is. */
  movingTo?: string
}

/** The Log Store's engine and disk budget (FLOWMON_LOG_STORE_MAX_GB; maxBytes is 0 without one). */
export type LogStoreStatus = {
  engine: string
  usedBytes: number
  maxBytes: number
  overBudget: boolean
  /** Set while the Log Store takes no lines and they wait in the write queue. */
  retrying?: boolean
  /** The engine the Log Store is being moved to, while it is. */
  movingTo?: string
}

export type Status = {
  appStore?: AppStoreStatus
  collection?: CollectionStatus
  flowStore?: FlowStoreCapStatus
  logStore?: LogStoreStatus
}

export function fetchStatus(signal?: AbortSignal) {
  return getJSON<Status>("/api/status", signal)
}

export type FlowStoreInfo = {
  /** The engine Flow Data is in: "duckdb" until it is moved. */
  engine: string
  /** Where Flow Data is when it isn't in the Flow Store's file: the connection's name. */
  location?: string
  /** The Flow Store's file, which holds the settings and state whatever the engine, and a backup replaces to restore. */
  path: string
  /** What the data takes; space freed by drops is reused before the file grows. */
  usedBytes: number
  fileBytes: number
  /** 0 without a cap. */
  maxBytes: number
  cap?: {
    checked?: string
    /** Still over the cap with nothing left the cap may drop. */
    over: boolean
    lastDrop?: string
    dropped: string[]
  }
  memoryBytes: number
  memoryLimit: string
  threads: number
  rawDays: number
  oldestRawDay?: string
  /** Whether FLOWMON_BACKUP_TOKEN is set. */
  backupToken: boolean
}

export function fetchFlowStore(signal?: AbortSignal) {
  return getJSON<FlowStoreInfo>("/api/flow-store", signal)
}

export const flowStoreBackupURL = "/api/flow-store/backup"

export type LogStoreInfo = {
  /** Why the Log Store cannot be read, when it cannot. */
  unavailable?: string
  engine: string
  /** The Log Store's file; empty when an external engine holds it. */
  path: string
  /** Where an external engine holds it: the connection's name. */
  location?: string
  usedBytes: number
  fileBytes: number
  /** The disk budget; 0 without one. */
  maxBytes: number
  budget?: {
    checked?: string
    /** Still over the budget with only today's logs left to drop. */
    over: boolean
    lastDrop?: string
    /** The days the budget dropped at lastDrop, as UTC midnights. */
    dropped: string[]
  }
  retentionDays: number
  /** How many days hold logs, and the oldest. */
  days: number
  oldestDay?: string
  /** retrying is why the Log Store takes no lines right now, while they wait here. */
  queue: { queued: number; capacity: number; retrying?: string }
  /** Lines per Data Source since Flowmon started. */
  sources: { source: string; accepted: number; refused: number; failed: number }[]
}

export function fetchLogStore(signal?: AbortSignal) {
  return getJSON<LogStoreInfo>("/api/log-store", signal)
}

/** What each Data Source with stored lines takes. `complete` is false while that is still measured. */
export type LogStoreSizes = {
  complete: boolean
  /** bytes is an estimate: a share of the Log Store's usedBytes. */
  sources: { source: string; lines: number; bytes: number }[]
}

export function fetchLogStoreSizes(signal?: AbortSignal) {
  return getJSON<LogStoreSizes>("/api/log-store/sizes", signal)
}

/** The kinds of Flow Data that can be deleted by age; hour goes only with minute, minute only with raw. */
export type FlowKind = "raw" | "minute" | "hour" | "dns"

const oldFlowDataURL = (kinds: FlowKind[], olderThanDays: number) =>
  `/api/flow-store/old?${new URLSearchParams([["olderThanDays", String(olderThanDays)], ...kinds.map((k) => ["kind", k])])}`

/** The whole days that deleteOldFlowData would delete of each kind. */
export type OldFlowData = Partial<Record<FlowKind, { days: number; oldest?: string; newest?: string }>>

export const fetchOldFlowData = (kinds: FlowKind[], olderThanDays: number, signal?: AbortSignal) =>
  getJSON<OldFlowData>(oldFlowDataURL(kinds, olderThanDays), signal)

/** done is false when the server goes on with it. */
export const deleteOldFlowData = (kinds: FlowKind[], olderThanDays: number) =>
  deleteJSON<{ done: boolean; dropped: string[] }>(oldFlowDataURL(kinds, olderThanDays))

export type RetentionSetting = { seconds: number; locked: boolean; env: string }

export type Settings = {
  /** Where Flowmon is reached, for links in notifications; empty when not set. */
  publicUrl: { value: string; locked: boolean; env: string }
  /** Days after a new install's first Flows that first-time Events are recorded but not sent. */
  learningDays: number
  /** The internet line's speed in bits per second; 0 when not set. */
  line: { downBps: number; upBps: number }
  localNetworks: { value: string[]; defaults: string[]; locked: boolean; env: string }
  retention: Record<"raw" | "minute" | "hour" | "dns" | "logs", RetentionSetting>
  /** Days the logs of a Data Source are kept, by its ID, when that is not `retention.logs`. */
  logSourceRetentionDays?: Record<string, number>
  minRetentionDays: number
  maxRetentionDays: number
}

export function fetchSettings(signal?: AbortSignal) {
  return getJSON<Settings>("/api/settings", signal)
}

export const saveSettings = (change: {
  localNetworks?: string[]
  retentionDays?: Partial<Record<"raw" | "minute" | "hour" | "dns" | "logs", number>>
  /** How long the logs of single Data Sources are kept, by ID; null: like the rest. */
  logSourceRetentionDays?: Record<string, number | null>
  line?: { downBps: number; upBps: number }
  publicUrl?: string
  learningDays?: number
}) => putJSON<Settings>("/api/settings", change)

/** How a Data Source setting is entered: secret ones are never sent back. */
export type SourceFieldType = "text" | "url" | "secret" | "bool" | "select"

export type SourceField = {
  key: string
  label: string
  help?: string
  type: SourceFieldType
  required?: boolean
  default?: string
  /** A select's choices; "" means none. */
  options?: string[]
  /** Where the source connects. Changing it means entering the secret fields again. */
  endpoint?: boolean
  /** A secret Flowmon makes, shown once when the source is added or rotated. */
  generated?: boolean
  /** The switch that turns this field on: the form draws it beside the switch, disabled while it is off. */
  enabledBy?: string
  /** The section of the docs that says more, as a path under docs/: "logs.md#ports-and-docker". */
  docs?: string
}

/** A kind of Data Source, such as AdGuard Home. */
export type SourceCategory = "enrichment" | "logs"

export type SourceKind = {
  name: string
  title: string
  category: SourceCategory
  description: string
  /** Names the last success on a row: "Last line received". */
  successLabel?: string
  /** For kinds senders push to: the path after the address, such as "/otlp". */
  receivePath?: string
  /** The sender can't send a header: the key is the last part of the address, after receivePath. */
  keyInPath?: boolean
  fields: SourceField[]
}

export type SourceState = "disabled" | "starting" | "ok" | "failing"

/** What went wrong, as `internal/diagnosis` classifies an error. The UI words it (see components/diagnosis.tsx). */
export type DiagnosisCode =
  | "port_in_use"
  | "port_denied"
  | "connection_refused"
  | "timeout"
  | "credentials_rejected"
  | "dns_failed"
  | "tls"
  | "unreachable"
  | "no_lines"
  | "secrets_unreadable"
  | "unknown_kind"
  | "unknown"

export type Diagnosis = {
  code: DiagnosisCode
  params?: Record<string, string>
  /** The error's own text, for "Technical details". */
  raw: string
}

/**
 * The answer to a Test: what it found, or why it failed. A failure is only a diagnosis, so the raw
 * error text reaches the page only through <Diagnosis>. `cause` and `headline` are the producer's own words for it.
 */
export type TestAnswer =
  | { ok: true; message: string }
  | { ok: false; diagnosis: Diagnosis; cause?: string; headline?: string }

/** A Test's answer as the server sends it. */
type TestAnswerWire = { ok: boolean; message: string; diagnosis?: Diagnosis }

const testAnswer = ({ ok, message, diagnosis }: TestAnswerWire): TestAnswer =>
  ok ? { ok, message } : { ok, diagnosis: diagnosisOf({ diagnosis, message }) ?? { code: "unknown", raw: "" } }

export type SourceHealth = {
  state: SourceState
  since: string
  lastSuccess?: string
  detail?: string
  lastError?: string
  /** What went wrong, set while it fails. Its raw text is the diagnosis's `raw`. */
  diagnosis?: Diagnosis
  warnings?: string[]
}

/** A health as the server sends it: the raw `error` beside its diagnosis. */
type SourceHealthWire = SourceHealth & { error?: string }

type WithHealthWire<T extends { health: SourceHealth }> = Omit<T, "health"> & { health: SourceHealthWire }

/** Something with a Source health, its error parsed into a diagnosis. */
function withHealth<T extends { health: SourceHealth }>({ health: { error, ...health }, ...rest }: WithHealthWire<T>): T {
  return { ...rest, health: { ...health, diagnosis: diagnosisOf({ diagnosis: health.diagnosis, error }) } } as T
}

/** A configured Data Source: settings without their secrets, which secretsSet lists. */
export type DataSource = {
  id: string
  kind: string
  name: string
  enabled: boolean
  settings: Record<string, string>
  created: string
  secretsSet: string[]
  /** Set by FLOWMON_SOURCE_* environment variables: not editable here. */
  locked: boolean
  health: SourceHealth
  /** Secrets Flowmon just made, by field key. Only the answer to adding or rotating has it. */
  generated?: Record<string, string>
}

export type SourceInput = { kind: string; name: string; enabled: boolean; settings: Record<string, string> }

/** A Data Source as the server sends it, for test fixtures. */
export type DataSourceWire = WithHealthWire<DataSource>

export async function fetchSources(signal?: AbortSignal): Promise<{ kinds: SourceKind[]; sources: DataSource[] }> {
  const { kinds, sources } = await getJSON<{ kinds: SourceKind[]; sources: DataSourceWire[] }>("/api/sources", signal)
  return { kinds, sources: sources.map(withHealth<DataSource>) }
}

export const createSource = async (s: SourceInput) => withHealth<DataSource>(await postJSON<DataSourceWire>("/api/sources", s))

export const updateSource = async (id: string, s: SourceInput) =>
  withHealth<DataSource>(await putJSON<DataSourceWire>(`/api/sources/${encodeURIComponent(id)}`, s))

/** Makes a new key for a source; the answer shows it once. */
export const rotateSource = async (id: string) =>
  withHealth<DataSource>(await postJSON<DataSourceWire>(`/api/sources/${encodeURIComponent(id)}/rotate`, {}))

/** Log lines that were deleted: how many, or `done: false` while the server goes on deleting them, with the `id` to ask by. */
export type DeletedLines = { done: boolean; lines: number; id?: string }

/** Deletes a Data Source, with `lines` its log lines too. */
export async function deleteSource(id: string, lines = false): Promise<DeletedLines | undefined> {
  const path = `/api/sources/${encodeURIComponent(id)}`
  if (lines) return deleteJSON<DeletedLines>(`${path}?lines=true`)
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

/** Connects once with these settings; with an id, empty secrets mean the stored ones. */
export const testSource = async (s: SourceInput & { id?: string }) =>
  testAnswer(await postJSON<TestAnswerWire>("/api/sources/test", s))

export type ChannelFieldType = "text" | "url" | "secret" | "select" | "number" | "list" | "decimal" | "device" | "logfilter"

/** One setting of a kind of Notification Channel; the form is rendered from these. */
export type ChannelField = {
  key: string
  label: string
  type: ChannelFieldType
  required?: boolean
  default?: string
  options?: { value: string; label: string }[]
  placeholder?: string
  help?: string
  multiline?: boolean
  /** Where the Channel connects. Changing it means entering its secrets again. */
  endpoint?: boolean
}

export type ChannelKind = { kind: string; name: string; fields: ChannelField[] }

export type ChannelTestResult = { at: string } & TestAnswer

/**
 * A configured Notification Channel: settings without their secrets, which secretsSet lists.
 * Someone who can change neither Rules nor Channels gets only id, kind, kindName, name and
 * enabled of a shared one.
 */
export type Channel = {
  id: string
  kind: string
  kindName: string
  name: string
  enabled: boolean
  settings: Record<string, string>
  secretsSet: string[]
  /** Why it can't be used, such as secrets that can't be decrypted. */
  problem?: Diagnosis
  lastTest?: ChannelTestResult
  /** What a viewer gets instead of `problem` and `lastTest`: that it fails, without why, and when it was last tested. */
  failing?: boolean
  testedAt?: string
  created: string
  updated: string
}

/** A Channel as the server sends it: `problem` and the last test's error as raw text. */
export type ChannelWire = Omit<Channel, "problem" | "lastTest"> & { problem?: string; lastTest?: { at: string } & TestAnswerWire }

const parseChannel = ({ problem, lastTest, ...c }: ChannelWire): Channel => ({
  ...c,
  problem: diagnosisOf({ error: problem }),
  lastTest: lastTest && { at: lastTest.at, ...testAnswer(lastTest) },
})

/**
 * A Channel as it is saved. A secret that is absent keeps its stored value; an empty one
 * clears it.
 */
export type ChannelInput = {
  kind: string
  name: string
  enabled: boolean
  settings: Record<string, string>
  secrets: Record<string, string>
}

/**
 * The calls that work on a set of Channels: the shared ones, or the personal ones of a
 * user. Both sit under a base path and have the same routes, so one Channel form serves
 * both.
 */
export type ChannelApi = {
  list: (signal?: AbortSignal) => Promise<Channel[]>
  create: (c: ChannelInput) => Promise<Channel>
  update: (id: string, c: ChannelInput) => Promise<Channel>
  remove: (id: string) => Promise<void>
  test: (id: string) => Promise<TestAnswer>
  testInput: (c: ChannelInput & { id?: string }) => Promise<TestAnswer>
}

/** The Channel calls under `base`: `/api/notifications` for the shared ones, `/api/me/notifications` for your own. */
export function channelApi(base: string, list: (signal?: AbortSignal) => Promise<Channel[]>): ChannelApi {
  const one = (id: string) => `${base}/channels/${encodeURIComponent(id)}`
  return {
    list,
    create: async (c) => parseChannel(await postJSON<ChannelWire>(`${base}/channels`, c)),
    update: async (id, c) => parseChannel(await putJSON<ChannelWire>(one(id), c)),
    remove: async (id) => {
      const response = await request(one(id), { method: "DELETE" })
      if (!response.ok) await parse(one(id), response)
    },
    test: async (id) => testAnswer(await postJSON<TestAnswerWire>(`${one(id)}/test`, {})),
    testInput: async (c) => testAnswer(await postJSON<TestAnswerWire>(`${base}/channels/test`, c)),
  }
}

export const fetchChannelKinds = (signal?: AbortSignal) => getJSON<ChannelKind[]>("/api/notifications/kinds", signal)

export const fetchChannels = async (signal?: AbortSignal) =>
  (await getJSON<ChannelWire[]>("/api/notifications/channels", signal)).map(parseChannel)

/** The shared Channels: what a Rule or Report can name. Testing sends a message; a failing far end is ok: false, with its answer. */
export const sharedChannels = channelApi("/api/notifications", fetchChannels)

/** A user as a Recipient: `problem` says why a message to them would go nowhere. */
export type NotificationUser = { id: string; username: string; disabled: boolean; readsLogs: boolean; problem?: string }

export const fetchNotificationUsers = (signal?: AbortSignal) => getJSON<NotificationUser[]>("/api/notifications/users", signal)

/** A Recipient that is a user is "user:" and their id; a Channel is its id. */
export const userRecipient = (id: string) => `user:${id}`

/** The SMTP Channel users' email addresses are reached through; empty for none. */
export const fetchUserEmailChannel = (signal?: AbortSignal) => getJSON<{ channel: string }>("/api/notifications/user-email", signal)

export const saveUserEmailChannel = (channel: string) => putJSON<{ channel: string }>("/api/notifications/user-email", { channel })

/** A user's notification settings and personal Channels. */
export type UserNotifications = {
  id: string
  username: string
  email: { address: string; use: boolean; available: boolean }
  /** The Rules the user turned off for themselves. */
  mutedRules: string[]
  channels: Channel[]
  /** The kinds of Channel the user can add. */
  kinds: ChannelKind[]
  /** Why a message to the user goes nowhere; empty when it reaches them. */
  problem?: string
}

export type UserNotificationsUpdate = { useEmail?: boolean; mutedRules?: string[] }

type UserNotificationsWire = Omit<UserNotifications, "channels"> & { channels: ChannelWire[] }

const parseUserNotifications = (u: UserNotificationsWire): UserNotifications => ({ ...u, channels: u.channels.map(parseChannel) })

/** The notification settings of one user: `/api/me/notifications` for your own, `/api/users/<id>/notifications` for an admin. */
export function userNotificationsApi(base: string) {
  const fetch = async (signal?: AbortSignal) => parseUserNotifications(await getJSON<UserNotificationsWire>(base, signal))
  return {
    base,
    fetch,
    save: async (u: UserNotificationsUpdate) => parseUserNotifications(await putJSON<UserNotificationsWire>(base, u)),
    channels: channelApi(base, async (signal) => (await fetch(signal)).channels),
  }
}

export type UserNotificationsApi = ReturnType<typeof userNotificationsApi>

export const myNotifications = userNotificationsApi("/api/me/notifications")
export const notificationsOf = (userId: string) => userNotificationsApi(`/api/users/${encodeURIComponent(userId)}/notifications`)

/** What became of an Event for one Channel. */
export type NotificationDelivery = {
  channel: string
  channelName: string
  state: "pending" | "sent" | "failed" | "suppressed"
  attempts: number
  next?: string
  sentAt?: string
  /** Why the last try failed, as classified when it happened; one stored before Flowmon kept diagnoses reads as unknown. */
  diagnosis?: Diagnosis
  /** Why it was suppressed: "muted", "cooldown", "learning", "ongoing", "network", or a Channel that can't be used. */
  reason?: string
  /** The id of the Event whose message carried this one, when it was batched. */
  batch?: string
  /** The id of the user the message was for, when a Rule named a user. */
  user?: string
}

export type NotificationEvent = {
  id: string
  time: string
  rule: string
  ruleName: string
  kind: string
  kindLabel: string
  /** What it is about: a Device's MAC, a Data Source's id, or "collection". */
  subject: string
  title: string
  body: string
  /** The page of what caused it, a path from the Flowmon root; absent for a kind without one. */
  link?: { label: string; path: string }
  /** Further pages the user may open, such as System logs around this time for an Admin. */
  moreLinks?: { label: string; path: string }[]
  /** Set when the message isn't the usual one, such as when the Rule's own template failed. */
  note?: string
  /** The error a Data Source failing Event reports, as it was classified when it happened. */
  diagnosis?: Diagnosis
  /** The DNS servers a bypass Event names; absent for other kinds. */
  servers?: string[]
  /** The day's Event of a bypass that was reported before and goes on. */
  ongoing?: boolean
  deliveries: NotificationDelivery[]
}

export type NotificationEventQuery = {
  kind?: string
  subject?: string
  from?: string
  to?: string
  /** Only Events that are a problem: Flows stopped, a Data Source unhealthy, or a message that failed to deliver. */
  problems?: boolean
  limit?: number
  offset?: number
}

type NotificationDeliveryWire = NotificationDelivery & { error?: string }
export type NotificationEventWire = Omit<NotificationEvent, "deliveries"> & { deliveries: NotificationDeliveryWire[] }

const parseEvent = ({ deliveries, ...e }: NotificationEventWire): NotificationEvent => ({
  ...e,
  deliveries: deliveries.map(({ error, ...d }) => ({ ...d, diagnosis: diagnosisOf({ diagnosis: d.diagnosis, error }) })),
})

export async function fetchNotificationEvents(q: NotificationEventQuery, signal?: AbortSignal) {
  const params = new URLSearchParams()
  for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== "" && v !== false) params.set(k, v === true ? "1" : String(v))
  const { events, total } = await getJSON<{ events: NotificationEventWire[]; total: number }>(`/api/notifications/events?${params}`, signal)
  return { events: events.map(parseEvent), total }
}

/**
 * A run of Events of one Rule, kind and subject, each within 6 hours of the one before it. A subject's
 * DNS bypass Events are one run, without the daily ones of a bypass that goes on.
 */
export type EventRun = {
  rule: string
  ruleName: string
  kind: string
  kindLabel: string
  subject: string
  /** The newest Event's. */
  title: string
  count: number
  newest: string
  /** How many distinct servers its DNS bypass Events name. */
  addresses: number
  /** An Event of it is a problem: Flows stopped, a Data Source unhealthy, or a message that failed. */
  problem: boolean
}

/** A Channel's newest delivery that was sent or failed, at the time of its Event. */
export type ChannelLatestDelivery = { channel: string; failed: boolean; at: string; error?: string; diagnosis?: Diagnosis }

/** What Needs attention reads of the last day's Events, counted over all of them. */
export type EventDigest = { events: number; runs: EventRun[]; channels: ChannelLatestDelivery[] }

export function fetchEventDigest(signal?: AbortSignal) {
  return getJSON<EventDigest>("/api/notifications/attention", signal)
}

/** A thing a Message Template can use, such as `.Device.Name`, with its value in the example. */
export type MessagePlaceholder = { name: string; example: string; list?: boolean }

/** The user's own title and body for one kind of Event; an empty part keeps the built-in one. */
export type MessageOverride = { title: string; body: string }

/** One kind of Event a Rule reports, with its built-in message (a Go text/template) and the Rule's own. */
export type NotificationKind = {
  kind: string
  label: string
  recovery?: boolean
  title: string
  body: string
  override: MessageOverride
  placeholders: MessagePlaceholder[]
}

export type NotificationRule = {
  id: string
  template: string
  name: string
  /** What the Rule does, in words. */
  sentence: string
  kinds: NotificationKind[]
  builtin: boolean
  enabled: boolean
  /** Channel ids, and users as `user:<id>`. */
  recipients: string[]
  cooldownSeconds: number
  batches: boolean
  /** The parameters of a Rule made from a Rule Template; the fields are the template's. */
  values?: Record<string, string>
  /** The template's settings; empty for a Rule with none. */
  params: RuleField[]
  /** Why the Rule can't measure anything now, such as no WAN Interface. */
  problem?: string
  /** When the Rule last started a message; null if it never did. */
  lastFired: string | null
  /** A delivery of the Rule's latest message failed. */
  lastSendFailed?: boolean
}

export type NotificationRuleUpdate = {
  enabled?: boolean
  recipients?: string[]
  cooldownSeconds?: number
  params?: Record<string, string>
  /** Replaces all the Rule's own messages, by kind; a kind left out uses the built-in one. */
  messages?: Record<string, MessageOverride>
}

/** One setting of a Rule Template; shown only while another field has one of some values (`when`). */
export type RuleField = ChannelField & { when?: string }

/** A Rule Template a Rule can be made from. */
export type RuleTemplate = { id: string; name: string; sentence: string; params: RuleField[] }

export const fetchRuleTemplates = (signal?: AbortSignal) => getJSON<RuleTemplate[]>("/api/notifications/templates", signal)

export type NotificationRuleInput = {
  template: string
  params: Record<string, string>
  recipients: string[]
  cooldownSeconds: number
  enabled?: boolean
}

export const createNotificationRule = (r: NotificationRuleInput) => postJSON<NotificationRule>("/api/notifications/rules", r)

export async function deleteNotificationRule(id: string) {
  const path = `/api/notifications/rules/${encodeURIComponent(id)}`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

/** What a Rule would have done over the last 7 days. */
export type RulePreview = {
  sentence: string
  from: string
  to: string
  sent: number
  held: number
  dataSince: string | null
  fires: { time: string; subject: string; measured: string; held?: boolean }[]
}

export const previewNotificationRule = (r: { template: string; params: Record<string, string>; cooldownSeconds: number }) =>
  postJSON<RulePreview>("/api/notifications/rules/preview", r)

export const fetchNotificationRules = (signal?: AbortSignal) => getJSON<NotificationRule[]>("/api/notifications/rules", signal)

export const updateNotificationRule = (id: string, u: NotificationRuleUpdate) =>
  putJSON<NotificationRule>(`/api/notifications/rules/${encodeURIComponent(id)}`, u)

/** A template filled in. `source` is the Rule's latest Event of the kind, or the example when it has none. */
export type MessagePreview = { title: string; body: string; source: "event" | "sample"; error?: string; field?: string }

export const previewMessage = (rule: string, m: { kind: string; title: string; body: string }, signal?: AbortSignal) =>
  postJSON<MessagePreview>(`/api/notifications/rules/${encodeURIComponent(rule)}/message/preview`, m, signal)

export type MuteLength = "1h" | "1d" | "1w" | "forever"

export type NotificationMute = { subject: string; until: string | null; created: string; by?: string }

export const fetchNotificationMutes = (signal?: AbortSignal) => getJSON<NotificationMute[]>("/api/notifications/mutes", signal)

export const muteNotifications = (subject: string, duration: MuteLength) =>
  postJSON<NotificationMute>("/api/notifications/mutes", { subject, duration })

export async function unmuteNotifications(subject: string) {
  const path = `/api/notifications/mutes/${encodeURIComponent(subject)}`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

export type DNSPoint = { t: string; queries: number; blocked: number }
export type DNSName = { name: string; queries: number; blocked: number; clients: number; last: string }
export type DNSClient = { client: string; clientName?: string; queries: number; blocked: number; last: string }
export type DNSUpstream = { upstream: string; queries: number; avgMs: number; p95Ms: number }
export type DNSAnswer = { address: string; queries: number; last: string }

/** Lookups in a range: the network's, one Local Host's or one domain's (then topNames are full names). */
export type DNSSummary = {
  from: string
  to: string
  stepSeconds: number
  queries: number
  blocked: number
  clients: number
  /** Lookups per minute. */
  points: DNSPoint[]
  topNames: DNSName[]
  topBlocked: DNSName[]
  topClients: DNSClient[]
  upstreams: DNSUpstream[]
  answers?: DNSAnswer[]
  /** The oldest day of DNS Queries kept. */
  since?: string
}

export function fetchDNS(range: RangeParams, opts: { host?: string; domain?: string }, signal?: AbortSignal) {
  const params = rangeParams(range)
  if (opts.host) params.set("host", opts.host)
  if (opts.domain) params.set("domain", opts.domain)
  return getJSON<{ result: DNSSummary; dnsSources: number; sharedAddresses?: SharedAddress[] }>(`/api/dns?${params}`, signal)
}

export type DeviceAddress = { address: string; firstSeen: string; lastSeen: string }

/** A Device: a MAC address and the addresses it used (ADR 0005). */
export type Device = {
  mac: string
  vendor?: string
  /** Randomized (locally administered): it may change, and has no vendor. */
  privateMac?: boolean
  /** A router hop's MAC, never a Device. */
  router?: boolean
  /** Most recently seen first, the merged MACs' included. */
  addresses: DeviceAddress[]
  /** The MACs counted as this Device: "auto" for Private Addresses with the same name. */
  merged?: { mac: string; vendor?: string; reason: "auto" | "manual"; mergedAt: string }[]
  /** The Device this MAC now counts as. */
  mergedInto?: string
  /** Where SNMP sources' neighbor tables saw it, most recently first. */
  neighbors?: {
    source: string
    sourceName?: string
    address: string
    ifIndex: number
    interface?: string
    firstSeen: string
    lastSeen: string
  }[]
}

/** A Device neighbor tables saw in a range that no Flow had. */
export type QuietDevice = { mac: string; vendor?: string; privateMac?: boolean; address: string; lastSeen: string }

export function fetchQuietDevices(range: RangeParams, signal?: AbortSignal) {
  return getJSON<{ devices: QuietDevice[] }>(`/api/devices/quiet?${rangeParams(range)}`, signal)
}

/** Counts mac as the Device into, with everything merged into mac. */
export const mergeDevice = (mac: string, into: string) =>
  postJSONNoContent(`/api/devices/${encodeURIComponent(mac)}/merge`, { into })

/** Undoes mac's merge: it counts as its own Device again. */
export async function splitDevice(mac: string) {
  const path = `/api/devices/${encodeURIComponent(mac)}/merge`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

async function postJSONNoContent(path: string, body: unknown) {
  const response = await request(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) })
  if (!response.ok) await parse(path, response)
}

export function fetchDevice(mac: string, signal?: AbortSignal) {
  return getJSON<Device>(`/api/devices/${encodeURIComponent(mac)}`, signal)
}

/** Something a Device did for the first time. */
export type FirstSeen = {
  dimension: "asn" | "country" | "domain" | "inbound_port"
  /** The ASN number, country code, Registrable Domain, or Service Port such as "22/tcp". */
  value: string
  /** The ASN Owner's name, for an ASN. */
  owner?: string
  firstSeen: string
  lastSeen: string
}

/** What a Device did for the first time, newest first. */
export function fetchFirstSeen(mac: string, signal?: AbortSignal) {
  return getJSON<{ items: FirstSeen[] }>(`/api/devices/${encodeURIComponent(mac)}/first-seen`, signal)
}

/** The Devices that used an address, most recently first. */
export function fetchDevicesAt(address: string, signal?: AbortSignal) {
  return getJSON<{ devices: Device[] }>(`/api/devices?address=${encodeURIComponent(address)}`, signal)
}

/** Names given to Devices, by MAC. Empty when the App Store is unavailable. */
export function fetchDeviceLabels(signal?: AbortSignal) {
  return getJSON<{ labels: Record<string, string> }>("/api/device-labels", signal)
}

/** Names a Device; an empty name removes its label. */
export const setDeviceLabel = (mac: string, name: string) =>
  putJSON<{ mac: string; name: string }>(`/api/device-labels/${encodeURIComponent(mac)}`, { name })

/**
 * A DNS server a Local Host or Device sent to. `bypass` says that this bypasses the DNS Data Sources,
 * as the DNS bypass Rule has it: false for what AdGuard Home or an Exporter itself asked.
 */
export type DNSServer = {
  server: string
  port: number
  flows: number
  bytes: number
  last: string
  kind: "source" | "exporter" | "other"
  bypass: boolean
}

export function fetchDNSServers(host: string, range: RangeParams, signal?: AbortSignal) {
  const params = rangeParams(range)
  params.set("host", host)
  return getJSON<{ servers: DNSServer[]; dnsSources: number }>(`/api/dns-servers?${params}`, signal)
}

export type SNMPInterface = {
  source: string
  ifIndex: number
  name: string
  alias?: string
  /** Bits per second; 0 when unknown. */
  speed: number
  up: boolean
  lastSeen: string
  /** The latest minute's rates and the last hour's errors; absent without recent counters. */
  now?: { at: string; inBps: number; outBps: number; hourErrors: number; hourDiscards: number }
}

/**
 * Device Health readings by name: uptime (s), cpu (%), memory_used and memory_total (bytes), wifi_clients, and
 * sensors as "<kind>:<name>" with kind temperature (°C), voltage (V), current (A), power (W) or fan (rpm).
 */
export type HealthMetrics = Record<string, number>

export type WifiClient = {
  mac: string
  ifIndex: number
  interface?: string
  /** dBm. */
  signal: number
  txRate: number
  rxRate: number
  connectedSeconds: number
  seen: string
}

export type SNMPDevice = {
  source: { id: string; name: string; enabled: boolean; health: SourceHealth }
  address: string
  exporter?: string
  interfaces: SNMPInterface[]
  /** The latest minute of Device Health; absent before the first poll. */
  health?: { at: string; metrics: HealthMetrics; boot?: string }
  wifi: WifiClient[]
}

export async function fetchSNMPDevice(id: string, signal?: AbortSignal): Promise<SNMPDevice> {
  const d = await getJSON<Omit<SNMPDevice, "source"> & { source: WithHealthWire<SNMPDevice["source"]> }>(
    `/api/snmp-devices/${encodeURIComponent(id)}`,
    signal,
  )
  return { ...d, source: withHealth(d.source) }
}

export type InterfacePoint = { t: string; inBps: number; outBps: number; errors: number; discards: number; coverage: number }

export function fetchInterfaceSeries(id: string, ifIndex: number, range: RangeParams, signal?: AbortSignal) {
  return getJSON<{ points: InterfacePoint[]; stepSeconds: number; restarts: string[] }>(
    `/api/snmp-devices/${encodeURIComponent(id)}/interfaces/${ifIndex}?${rangeParams(range)}`,
    signal,
  )
}

export type HealthPoint = { t: string; metrics: HealthMetrics }

/** A device's Device Health over a range, each reading's mean per bucket, and when it restarted. */
export function fetchDeviceHealth(id: string, range: RangeParams, signal?: AbortSignal) {
  return getJSON<{ points: HealthPoint[]; stepSeconds: number; restarts: string[] }>(
    `/api/snmp-devices/${encodeURIComponent(id)}/health?${rangeParams(range)}`,
    signal,
  )
}

/** The WAN's load from Interface Counters: every Exporter's WAN Interfaces that an SNMP source polls, summed. */
export type WANLoad = {
  interfaces: { source: string; sourceName: string; ifIndex: number; name: string; speed: number }[]
  /** inBps is download, outBps upload. */
  points: {
    t: string
    inBps: number
    outBps: number
    inBytes: number
    outBytes: number
    /** What Flows from the WAN's Exporters saw in and out in the same step; absent unless `flows`. */
    flowInBps?: number
    flowOutBps?: number
    /** The busiest single minute in the step, in and out; present for steps over a minute while minute counters are kept. */
    peakInBps?: number
    peakOutBps?: number
  }[]
  /** Whether the Flow figures were computed: false without an Exporter on the WAN. */
  flows: boolean
  /** The WAN Interfaces' Exporters, whose Flows the coverage counts. */
  exporters: string[]
  /** When Flows may still arrive: Flow rates after it can still grow. */
  flowsIncompleteFrom?: string
  stepSeconds: number
  /** The latest minute, when recent. */
  now?: { t: string; inBps: number; outBps: number }
  /** What load is measured against: the line set in Settings, else the interfaces' speed. */
  line: { downBps: number; upBps: number; fromSetting: boolean }
  /** What crossed the WAN over the range, and the polled seconds it covers (for an average rate). */
  total: { inBytes: number; outBytes: number; seconds: number }
}

export type DeviceHealthSummary = {
  source: string
  name: string
  state: SourceState
  at?: string
  metrics: HealthMetrics
  /** In the last day, newest first. */
  restarts: string[]
}

export type InterfaceProblem = {
  source: string
  sourceName: string
  ifIndex: number
  name: string
  alias?: string
  /** A named interface (one with a description) that is down. */
  down: boolean
  /** In the last hour, both directions. */
  errors: number
  discards: number
}

export type NetworkOverview = { wan: WANLoad | null; devices: DeviceHealthSummary[]; problems: InterfaceProblem[] }

export function fetchNetworkOverview(range: RangeParams, signal?: AbortSignal) {
  return getJSON<NetworkOverview>(`/api/overview/network?${rangeParams(range)}`, signal)
}

/** A RouterOS version, when it came out, and its release notes. */
export type RouterOSRelease = { version: string; released: string; changelog: string }

/** What an SNMP device runs, and the newest RouterOS on its update channel. */
export type DeviceSoftware = {
  source: string
  name: string
  version: string
  board?: string
  /** RouterBOARD firmware it booted, and the one its RouterOS brings; absent on a virtual router. */
  firmware?: string
  firmwareUpgrade?: string
  seen: string
  /** When version came out, when known. */
  released?: string
  channel: string
  /** Absent when MikroTik couldn't be asked; latestError says why. */
  latest?: RouterOSRelease
  latestError?: string
  updateAvailable: boolean
}

/** One of MikroTik's security notices. */
export type SecurityNotice = { title: string; link: string; published: string; summary: string }

export type RouterOSOverview = { devices: DeviceSoftware[]; notices: SecurityNotice[]; noticesError?: string }

export function fetchRouterOS(signal?: AbortSignal) {
  return getJSON<RouterOSOverview>("/api/overview/routeros", signal)
}

/** Who is using the internet now: the last few minutes' traffic with Remote IPs, by Device and by domain. */
export type UsageNow = {
  from: string
  to: string
  devices: { mac?: string; vendor?: string; privateMac?: boolean; host: string; inBps: number; outBps: number }[]
  domains: { domain: string; inBps: number; outBps: number; topMac?: string; topHost: string }[]
}

export function fetchUsageNow(signal?: AbortSignal) {
  return getJSON<UsageNow>("/api/overview/now", signal)
}

/** One Overview section in a user's saved layout; the id may be one this build doesn't know. */
export type SavedSection = { id: string; hidden: boolean }

/** The signed-in user's saved Overview layout; null when they have never saved one. */
export async function fetchOverviewLayout(signal?: AbortSignal): Promise<SavedSection[] | null> {
  return (await getJSON<{ sections: SavedSection[] | null }>("/api/me/overview-layout", signal)).sections
}

/** Saves the signed-in user's Overview layout. */
export async function saveOverviewLayout(sections: SavedSection[]): Promise<SavedSection[]> {
  return (await putJSON<{ sections: SavedSection[] }>("/api/me/overview-layout", { sections })).sections
}

/** Deletes the saved layout, so the user gets the default and new sections in their default places. */
export async function resetOverviewLayout() {
  const path = "/api/me/overview-layout"
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

/** Whether the signed-in user dismissed the Getting started card on the Overview. */
export function fetchGettingStarted(signal?: AbortSignal) {
  return getJSON<{ dismissed: boolean }>("/api/me/getting-started", signal)
}

export function saveGettingStarted(dismissed: boolean) {
  return putJSON<{ dismissed: boolean }>("/api/me/getting-started", { dismissed })
}

export type ReportFrequency = "daily" | "weekly" | "monthly"

/** A part of a Report; `image` says it has a chart that only email shows. */
export type ReportSection = { id: string; name: string; help: string; image?: boolean }

export const fetchReportSections = (signal?: AbortSignal) => getJSON<ReportSection[]>("/api/notifications/report-sections", signal)

/** A Report as it is edited. `at` is "08:00", `weekday` 0 (Sunday) to 6; title and intro are Message Templates, empty for the built-in wording. */
export type ReportInput = {
  name: string
  enabled: boolean
  frequency: ReportFrequency
  weekday: number
  at: string
  sections: string[]
  recipients: string[]
  title: string
  intro: string
}

export type ReportRunItem = {
  channel: string
  channelName: string
  state: "pending" | "sent" | "failed" | "suppressed"
  attempts: number
  /** Why a suppressed message was held back, in Flowmon's words; for a failed or pending one, the raw error behind `diagnosis`. */
  error?: string
  /** Why a failed or pending message wasn't sent. */
  diagnosis?: Diagnosis
  next?: string
  sentAt?: string
  user?: string
}

export type Report = ReportInput & {
  id: string
  schedule: string
  next?: string
  lastRun?: { from: string; to: string; started: string; items: ReportRunItem[] }
  created: string
  problem?: string
}

export const fetchReports = (signal?: AbortSignal) => getJSON<Report[]>("/api/notifications/reports", signal)
export const createReport = (r: ReportInput) => postJSON<Report>("/api/notifications/reports", r)
export const updateReport = (id: string, r: ReportInput) => putJSON<Report>(`/api/notifications/reports/${encodeURIComponent(id)}`, r)

export async function deleteReport(id: string) {
  const path = `/api/notifications/reports/${encodeURIComponent(id)}`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

/** A Report written for the last complete period: `html` is the email, `markdown` what chat Channels get. */
export type ReportPreview = { title: string; from: string; to: string; html: string; markdown: string }

export const previewReport = (r: ReportInput) => postJSON<ReportPreview>("/api/notifications/reports/preview", r)

export type ReportSendResult = { channel: string; channelName: string; ok: boolean; message: string }

export const sendReportNow = (id: string) => postJSON<ReportSendResult[]>(`/api/notifications/reports/${encodeURIComponent(id)}/send`, {})

/** One connection setting of a storage engine; the Storage engines card builds its form from these. */
export type StorageField = {
  key: string
  label: string
  type: "text" | "number" | "bool"
  /** Sealed at rest and never sent back. */
  secret?: boolean
  required?: boolean
  default?: string
  help?: string
}

export type StorageEngine = { name: string; label: string; fields: StorageField[] }

export type StorageConnection = {
  id: string
  name: string
  engine: string
  /** Secret fields are left out; secretsSet says which have a value. */
  values: Record<string, string>
  secretsSet: string[]
  /** Set by FLOWMON_<ENGINE>_* variables, so it can't be changed here. */
  fromEnv: boolean
  /** Why it can't be used now. */
  problem?: Diagnosis
}

type StorageConnectionWire = Omit<StorageConnection, "problem"> & { problem?: string }

const parseConnection = ({ problem, ...c }: StorageConnectionWire): StorageConnection => ({ ...c, problem: diagnosisOf({ error: problem }) })

/** A storage test's answer as the server sends it. `message` is in plain words. */
type StorageTestWire = {
  outcome: "ok" | "unreachable" | "wrong-login" | "missing-right" | "too-old" | "failed"
  message: string
  version?: string
  /** The error behind a failure, classified; absent when `message` is all there is. */
  diagnosis?: Diagnosis
}

export type StorageInput = { name: string; engine: string; values: Record<string, string> }

/**
 * A store's engine and move. Engines are a connection's id, or "duckdb" for the built-in one.
 * A move waits ("waiting" says why) when the new engine is down; writes go on to the old one.
 */
export type StoreMove = {
  store: string
  label: string
  phase: "idle" | "moving" | "paused" | "switched"
  active: string
  target?: string
  old?: string
  started?: string
  switched?: string
  daysTotal: number
  daysCopied: number
  recordsTotal: number
  recordsCopied: number
  etaSeconds?: number
  waiting?: Diagnosis
}

type StoreMoveWire = Omit<StoreMove, "waiting"> & { waiting?: string }

const parseMove = ({ waiting, ...m }: StoreMoveWire): StoreMove => ({ ...m, waiting: diagnosisOf({ error: waiting }) })

export async function fetchStorage(signal?: AbortSignal) {
  const s = await getJSON<{ engines: StorageEngine[]; connections: StorageConnectionWire[]; stores: StoreMoveWire[] }>("/api/storage", signal)
  return { engines: s.engines, connections: s.connections.map(parseConnection), stores: s.stores.map(parseMove) }
}

const movePath = (store: string) => `/api/storage/moves/${encodeURIComponent(store)}`

export const startStoreMove = async (store: string, target: string) => parseMove(await postJSON<StoreMoveWire>(movePath(store), { target }))
export const pauseStoreMove = async (store: string) => parseMove(await postJSON<StoreMoveWire>(`${movePath(store)}/pause`, {}))
export const cancelStoreMove = async (store: string) => parseMove(await postJSON<StoreMoveWire>(`${movePath(store)}/cancel`, {}))
export const resumeStoreMove = async (store: string) => parseMove(await postJSON<StoreMoveWire>(`${movePath(store)}/resume`, {}))
export const deleteOldCopy = async (store: string) => parseMove(await deleteJSON<StoreMoveWire>(`${movePath(store)}/old-copy`))

export const addStorageConnection = async (c: StorageInput) =>
  parseConnection(await postJSON<StorageConnectionWire>("/api/storage/connections", c))

export async function removeStorageConnection(id: string) {
  const path = `/api/storage/connections/${encodeURIComponent(id)}`
  const response = await request(path, { method: "DELETE" })
  if (!response.ok) await parse(path, response)
}

/** Pings a server. With an id, empty secrets mean the stored ones. */
export async function testStorage(c: { id?: string; engine: string; values: Record<string, string> }): Promise<TestAnswer> {
  const { outcome, message, diagnosis } = await postJSON<StorageTestWire>("/api/storage/test", c)
  if (outcome === "ok") return { ok: true, message }
  return { ok: false, diagnosis: diagnosisOf({ diagnosis, message })!, cause: message, headline: diagnosis ? undefined : storageHeadlines[outcome] }
}

/** A failed storage test's headline when the server gave only a message, such as a server that is too old. */
const storageHeadlines: Record<Exclude<StorageTestWire["outcome"], "ok">, string> = {
  unreachable: "Can't reach the server",
  "wrong-login": "The server refused the login",
  "missing-right": "The user is missing a right",
  "too-old": "The server is too old",
  failed: "The test failed",
}
