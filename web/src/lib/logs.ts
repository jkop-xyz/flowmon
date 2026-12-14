import { getJSON } from "@/lib/api"

/** The syslog scale Log Lines use, most severe first (internal/logstore). */
export const severityNames = ["emergency", "alert", "critical", "error", "warning", "notice", "info", "debug"] as const
export type SeverityName = (typeof severityNames)[number]

/** The Device a Log Line came from, matched by its sender address or its host name. */
export type LogDevice = { mac: string; label?: string; vendor?: string }

/** What a Device is called: the name it was given, else its vendor, else its MAC. */
export function deviceTitle(d: LogDevice): string {
  return d.label || (d.vendor ? `${d.vendor} device` : d.mac)
}

/** An address a line names: "sender" is where it came from, any other is one of the fields known to hold an IP. */
export type LogIP = { field: string; address: string; /** In the Local Networks: it has a Local Host page, not a Remote IP page. */ local: boolean }

export type LogLine = {
  time: string
  received: string
  source: string
  sender: string
  host: string
  app: string
  unit?: string
  container?: string
  severity: number
  severityName: SeverityName
  message: string
  fields?: Record<string, string>
  traceId?: string
  spanId?: string
  device?: LogDevice
  ips?: LogIP[]
}

/** "store": System logs couldn't read the Log Store, so it shows the ring buffer only. */
export type LogCutShort = "regexRange" | "timeout" | "limit" | "store" | "deviceAddresses"

/**
 * Where the log views read from. The Logs page reads the Log Store; System logs reads
 * Flowmon's own log (the ring buffer, then the Log Store). Same routes, same shapes.
 */
export type LogApi = { base: string }
export const logsApi: LogApi = { base: "/api/logs" }
export const systemLogsApi: LogApi = { base: "/api/system-logs" }

export type LogSearch = {
  lines: LogLine[]
  next: string
  scanned: number
  cutShort: LogCutShort[]
  searched?: { from: string; to: string }
}

export type LogFacet = { value: string; count: number }

export type LogFacets = {
  sources: LogFacet[]
  hosts: LogFacet[]
  apps: LogFacet[]
  units: LogFacet[]
  containers: LogFacet[]
  cutShort: LogCutShort[]
}

export type LogSession = { spanId: string; lines: LogLine[]; cutShort: LogCutShort[] }

/** The fields a line can be filtered on by one value, which are also what a group is by. */
export const dimensions = ["source", "host", "app", "unit", "container"] as const
export type Dimension = (typeof dimensions)[number]

export const groupings = ["unit", "container", "app"] as const
export type Grouping = (typeof groupings)[number]

/**
 * Everything the Logs page filters and shows, apart from the time range (which every page
 * keeps in the URL its own way). It lives in the URL, so a view can be shared.
 */
export type LogView = {
  /** Message contains this text, ignoring case. */
  q: string
  /** Message matches this RE2 expression. */
  regex: string
  /** Minimum severity. */
  severity: SeverityName | ""
  source: string
  host: string
  app: string
  unit: string
  container: string
  /** Other fields, each as "name=value". */
  fields: string[]
  trace: string
  /** A Device's MAC: lines from any address it used, or its name. */
  device: string
  /** An address: lines from it, or from the Device that used it. */
  address: string
  /** An IP address: lines whose sender, a field known to hold an IP, or message names it. */
  mention: string
  group: Grouping | ""
  /** The span ID whose Session is open. */
  session: string
}

export const emptyView: LogView = {
  q: "",
  regex: "",
  severity: "",
  source: "",
  host: "",
  app: "",
  unit: "",
  container: "",
  fields: [],
  trace: "",
  device: "",
  address: "",
  mention: "",
  group: "",
  session: "",
}

/** The filters a link can set that no menu shows. */
const originKeys = ["device", "address", "mention"] as const

const viewKeys = ["q", "regex", "severity", ...dimensions, "field", "trace", ...originKeys, "group", "session"] as const

/** The view a URL names; what it names badly is left unset. */
export function parseLogView(params: URLSearchParams): LogView {
  const severity = params.get("severity") ?? ""
  const group = params.get("group") ?? ""
  return {
    q: params.get("q") ?? "",
    regex: params.get("regex") ?? "",
    severity: severityNames.find((s) => s === severity) ?? "",
    source: params.get("source") ?? "",
    host: params.get("host") ?? "",
    app: params.get("app") ?? "",
    unit: params.get("unit") ?? "",
    container: params.get("container") ?? "",
    fields: params.getAll("field").filter((f) => f.indexOf("=") > 0),
    trace: params.get("trace") ?? "",
    device: params.get("device") ?? "",
    address: params.get("address") ?? "",
    mention: params.get("mention") ?? "",
    group: groupings.find((g) => g === group) ?? "",
    session: params.get("session") ?? "",
  }
}

/** `params` with the view's keys replaced by this view, and everything else (the time range) kept. */
export function withLogView(params: URLSearchParams, view: LogView): URLSearchParams {
  const next = new URLSearchParams(params)
  for (const key of viewKeys) next.delete(key)
  for (const key of ["q", "regex", "severity", ...dimensions, "trace", ...originKeys, "group", "session"] as const) {
    if (view[key]) next.set(key, view[key])
  }
  for (const f of view.fields) next.append("field", f)
  return next
}

/** Whether any filter narrows the view. Grouping and the open Session don't. */
export function isFiltered(view: LogView): boolean {
  return Object.entries(view).some(([k, v]) => k !== "group" && k !== "session" && (Array.isArray(v) ? v.length > 0 : v !== ""))
}

/** The filters as the log search API takes them. `window` bounds the time; Live tail has none. */
export function logQuery(view: LogView, window?: { from: Date; to: Date }): URLSearchParams {
  const p = new URLSearchParams()
  if (window) {
    p.set("from", window.from.toISOString())
    p.set("to", window.to.toISOString())
  }
  for (const key of ["severity", ...dimensions, "q", "regex", "trace", ...originKeys] as const) {
    if (view[key]) p.set(key, view[key])
  }
  for (const f of view.fields) p.append("field", f)
  return p
}

export const LOG_PAGE_SIZE = 100

export function fetchLogs(api: LogApi, query: URLSearchParams, cursor: string, signal?: AbortSignal, limit = LOG_PAGE_SIZE) {
  const p = new URLSearchParams(query)
  p.set("limit", String(limit))
  if (cursor) p.set("cursor", cursor)
  return getJSON<LogSearch>(`${api.base}?${p}`, signal)
}

export function fetchLogFacets(api: LogApi, query: URLSearchParams, signal?: AbortSignal) {
  return getJSON<LogFacets>(`${api.base}/facets?${query}`, signal)
}

/** How many lines match, for a count beside a link to them. */
export function fetchLogCount(query: URLSearchParams, signal?: AbortSignal) {
  return getJSON<{ count: number; cutShort: LogCutShort[] }>(`${logsApi.base}/count?${query}`, signal)
}

export function fetchLogSession(api: LogApi, spanId: string, signal?: AbortSignal) {
  return getJSON<LogSession>(`${api.base}/session/${encodeURIComponent(spanId)}`, signal)
}

/** The Live tail stream for these filters: the newest lines first, then each new line as it arrives. */
export function logTailURL(api: LogApi, query: URLSearchParams) {
  return `${api.base}/tail?${query}`
}

/** Lines as JSON Lines, one JSON object per line, newest first as shown. For attaching to a bug report. */
export function toJSONL(lines: LogLine[]): string {
  return lines.map((l) => JSON.stringify(l)).join("\n") + (lines.length > 0 ? "\n" : "")
}

/** A line's own message and where it came from: the unit if it has one, else the app. */
export function lineOrigin(line: LogLine): string {
  return line.unit || line.app
}

/** How each severity is drawn: its badge and the stripe at the start of its row. */
export const severityStyle: Record<SeverityName, { badge: string; stripe: string }> = {
  emergency: { badge: "border-red-600/40 bg-red-600/15 text-red-800 dark:text-red-300", stripe: "border-l-red-600" },
  alert: { badge: "border-red-600/40 bg-red-600/15 text-red-800 dark:text-red-300", stripe: "border-l-red-600" },
  critical: { badge: "border-red-600/40 bg-red-600/15 text-red-800 dark:text-red-300", stripe: "border-l-red-600" },
  error: { badge: "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-400", stripe: "border-l-red-500" },
  warning: { badge: "border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-300", stripe: "border-l-amber-500" },
  notice: { badge: "border-teal-600/30 bg-teal-600/10 text-teal-800 dark:text-teal-300", stripe: "border-l-teal-600" },
  info: { badge: "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-300", stripe: "border-l-blue-500" },
  debug: { badge: "border-border bg-muted text-muted-foreground", stripe: "border-l-transparent" },
}

/** A line's time of day to the millisecond, with the date when the lines span more than a day. */
export function formatLogTime(iso: string, withDate: boolean): string {
  const d = new Date(iso)
  const time = d.toLocaleTimeString(undefined, { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit", fractionalSecondDigits: 3 })
  return withDate ? `${d.toLocaleDateString(undefined, { day: "numeric", month: "short" })} ${time}` : time
}

/** The facet list of a dimension. */
export function facetsOf(facets: LogFacets | undefined, dim: Dimension): LogFacet[] {
  if (!facets) return []
  return { source: facets.sources, host: facets.hosts, app: facets.apps, unit: facets.units, container: facets.containers }[dim]
}
