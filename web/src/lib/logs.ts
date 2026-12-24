import { formatNumber } from "@/lib/format"
import { deleteJSON, getJSON, type DeletedLines, type DeviceRef } from "@/lib/api"

/** The syslog scale Log Lines use, most severe first (internal/logstore). */
export const severityNames = ["emergency", "alert", "critical", "error", "warning", "notice", "info", "debug"] as const
export type SeverityName = (typeof severityNames)[number]

/** What a Device is called: the name it was given, else its vendor, else its MAC. */
export function deviceTitle(d: DeviceRef): string {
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
  /** The Device it came from, matched by its sender address or its host name. */
  device?: DeviceRef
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
  /** The message, host, app, unit, container, sender or a field's value contains this text, ignoring case. */
  anywhere: string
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
  /** Whether Flowmon's own lines are shown too; undefined follows what this browser last chose (readOwnLines). */
  own?: boolean
}

export const emptyView: LogView = {
  anywhere: "",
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

/** The Data Source ID of Flowmon's own logs, which a Rule never matches (internal/logstore FlowmonSource). */
export const flowmonSource = "flowmon"

const ownLinesKey = "flowmon-logs-own"

/** Whether the Logs page shows Flowmon's own lines when its address doesn't say: yes, unless this browser switched them off. */
export function readOwnLines(): boolean {
  try {
    return localStorage.getItem(ownLinesKey) !== "0"
  } catch {
    // Storage can be unavailable (private mode, blocked cookies); show them.
    return true
  }
}

export function storeOwnLines(on: boolean) {
  try {
    localStorage.setItem(ownLinesKey, on ? "1" : "0")
  } catch {
    // Not remembered; the address still says it.
  }
}

/** The filters a link can set that no menu shows. */
const originKeys = ["device", "address", "mention"] as const

const viewKeys = ["anywhere", "q", "regex", "severity", ...dimensions, "field", "trace", ...originKeys, "group", "session", "own"] as const

/** The view a URL names; what it names badly is left unset. */
export function parseLogView(params: URLSearchParams): LogView {
  const severity = params.get("severity") ?? ""
  const group = params.get("group") ?? ""
  return {
    anywhere: params.get("anywhere") ?? "",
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
    own: params.has("own") ? params.get("own") !== "0" : undefined,
  }
}

/** `params` with the view's keys replaced by this view, and everything else (the time range) kept. */
export function withLogView(params: URLSearchParams, view: LogView): URLSearchParams {
  const next = new URLSearchParams(params)
  for (const key of viewKeys) next.delete(key)
  for (const key of ["anywhere", "q", "regex", "severity", ...dimensions, "trace", ...originKeys, "group", "session"] as const) {
    if (view[key]) next.set(key, view[key])
  }
  for (const f of view.fields) next.append("field", f)
  if (view.own !== undefined) next.set("own", view.own ? "1" : "0")
  return next
}

/** Whether any filter narrows the view. Grouping, the open Session and showing Flowmon's own lines don't. */
export function isFiltered(view: LogView): boolean {
  return Object.entries(view).some(([k, v]) => k !== "group" && k !== "session" && k !== "own" && (Array.isArray(v) ? v.length > 0 : v !== ""))
}

/**
 * The filters as the log search API takes them. `window` bounds the time; Live tail has none.
 * `mayHideOwn` leaves Flowmon's own lines out when the view hides them, unless it asks for that Data Source.
 */
export function logQuery(view: LogView, window?: { from: Date; to: Date }, mayHideOwn = false): URLSearchParams {
  const p = new URLSearchParams()
  if (window) {
    p.set("from", window.from.toISOString())
    p.set("to", window.to.toISOString())
  }
  for (const key of ["severity", ...dimensions, "anywhere", "q", "regex", "trace", ...originKeys] as const) {
    if (view[key]) p.set(key, view[key])
  }
  for (const f of view.fields) p.append("field", f)
  if (mayHideOwn && view.own === false && view.source !== flowmonSource) p.append("excludeSource", flowmonSource)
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

/** Lines per step by severity (GET /api/logs/histogram). Step i starts at `from` + i × `step` seconds. */
export type LogHistogram = {
  from: string
  to: string
  step: number
  /** The severities that have lines, most severe first, each with a count for every step. */
  series: { severity: SeverityName; counts: number[] }[]
  cutShort: LogCutShort[]
}

/** How many lines match per step, by severity, for the chart above the Logs list. */
export function fetchLogHistogram(query: URLSearchParams, signal?: AbortSignal) {
  return getJSON<LogHistogram>(`${logsApi.base}/histogram?${query}`, signal)
}

/** A step of the histogram: its start (`time`) and middle (`mid`) in ms, and its count of each severity, 0 for none. */
export type HistogramPoint = { time: number; mid: number } & Record<SeverityName, number>

/** The histogram as chart points, one per step. */
export function histogramPoints(h: LogHistogram): HistogramPoint[] {
  const from = new Date(h.from).getTime()
  const step = h.step * 1000
  const steps = h.series[0]?.counts.length ?? 0
  return Array.from({ length: steps }, (_, i) => {
    const point = { time: from + i * step, mid: from + i * step + step / 2 } as HistogramPoint
    for (const s of severityNames) point[s] = 0
    for (const s of h.series) point[s.severity] = s.counts[i]
    return point
  })
}

/** How many lines match, for a count beside a link to them. */
export function fetchLogCount(query: URLSearchParams, signal?: AbortSignal) {
  return getJSON<{ count: number; cutShort: LogCutShort[] }>(`${logsApi.base}/count?${query}`, signal)
}

/** How many lines deleteLogLines would delete. */
export function fetchLogDeleteCount(query: URLSearchParams, signal?: AbortSignal) {
  return fetchLogCount(new URLSearchParams([...query, ["forDelete", "true"]]), signal)
}

/** Deletes the lines that match, of the Data Sources it names. */
export const deleteLogLines = (query: URLSearchParams) => deleteJSON<DeletedLines>(`${logsApi.base}?${query}`)

/** How far a delete is that went on after its answer. */
export const fetchLogDelete = (id: string) => getJSON<DeletedLines>(`${logsApi.base}/deletes/${encodeURIComponent(id)}`)

export const lineCount = (n: number) => `${formatNumber(n)} ${n === 1 ? "line" : "lines"}`

/** What a toast says once lines were deleted, or while the server goes on with it. */
export const deletedWords = (d: DeletedLines) =>
  d.done ? `${lineCount(d.lines)} deleted.` : "The log lines are being deleted. That can take a few minutes."

/** What the view filters on besides the Data Source, each in words: "from host edge", "with “timeout”". */
export function filterWords(view: LogView): string[] {
  return [
    view.severity && `${view.severity} or more severe`,
    view.anywhere && `with “${view.anywhere}”`,
    view.q && `with “${view.q}” in the message`,
    view.regex && `matching ${view.regex}`,
    view.host && `from host ${view.host}`,
    view.app && `from app ${view.app}`,
    view.unit && `from unit ${view.unit}`,
    view.container && `from container ${view.container}`,
    ...view.fields.map((f) => `with ${f}`),
    view.trace && `of trace ${view.trace}`,
    view.device && `from Device ${view.device}`,
    view.address && `from ${view.address}`,
    view.mention && `naming ${view.mention}`,
  ].filter((w): w is string => !!w)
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

/** The field that keeps a journal entry's cursor, which a search anywhere skips (internal/logstore CursorField). */
const cursorField = "__CURSOR"

/** The part of a long value around `at`, so that a match in it can be seen. */
function excerpt(value: string, at: number, length: number): string {
  const around = 30
  const from = Math.max(0, at - around)
  const to = Math.min(value.length, at + length + around)
  return `${from > 0 ? "…" : ""}${value.slice(from, to)}${to < value.length ? "…" : ""}`
}

/**
 * Where a line has the text of a search anywhere, when its message doesn't: the first of its
 * properties and fields, and the value around the text. `shown` are the values its row shows anyway.
 */
export function matchOutsideMessage(line: LogLine, text: string, shown: (string | undefined)[] = []): { name: string; value: string } | undefined {
  const needle = text.toLowerCase()
  const has = (v: string | undefined) => !!v && v.toLowerCase().includes(needle)
  if (!needle || [line.message, ...shown].some(has)) return
  const fields = Object.entries(line.fields ?? {}).filter(([name]) => name !== cursorField)
  const places: [string, string | undefined][] = [
    ["host", line.host],
    ["app", line.app],
    ["unit", line.unit],
    ["container", line.container],
    ...fields.sort(([a], [b]) => a.localeCompare(b)),
    ["sender", line.sender],
    ["traceId", line.traceId],
    ["spanId", line.spanId],
  ]
  const found = places.find(([, v]) => has(v))
  if (!found) return
  const [name, value = ""] = found
  return { name, value: excerpt(value, value.toLowerCase().indexOf(needle), needle.length) }
}

/** A line's own message and where it came from: the unit if it has one, else the app. */
export function lineOrigin(line: LogLine): string {
  return line.unit || line.app
}

const severeBadge = "border-destructive/50 bg-destructive/15 font-semibold text-destructive"

/**
 * How each severity is drawn: its badge and the stripe at the start of its row. The scale runs
 * grey (debug, notice), blue (info), amber (warning), red (error, then the severe three).
 */
export const severityStyle: Record<SeverityName, { badge: string; stripe: string }> = {
  emergency: { badge: severeBadge, stripe: "border-l-destructive" },
  alert: { badge: severeBadge, stripe: "border-l-destructive" },
  critical: { badge: severeBadge, stripe: "border-l-destructive" },
  error: { badge: "border-destructive/30 bg-destructive/10 text-destructive", stripe: "border-l-destructive/70" },
  warning: { badge: "border-warning/40 bg-warning/15 text-warning-foreground", stripe: "border-l-warning" },
  info: { badge: "border-info/30 bg-info/10 text-info-foreground", stripe: "border-l-info" },
  notice: { badge: "border-border bg-muted text-foreground", stripe: "border-l-muted-foreground/50" },
  debug: { badge: "border-border bg-muted text-muted-foreground", stripe: "border-l-transparent" },
}

/**
 * Each severity's colour in a chart, on the badges' scale: reds from emergency (darkest) to error
 * (lightest), amber warning, grey notice, blue info, and a faint grey debug.
 */
export const severityColors: Record<SeverityName, string> = {
  emergency: "color-mix(in oklab, var(--destructive) 55%, var(--foreground))",
  alert: "color-mix(in oklab, var(--destructive) 78%, var(--foreground))",
  critical: "var(--destructive)",
  error: "color-mix(in oklab, var(--destructive) 60%, var(--background))",
  warning: "var(--warning)",
  notice: "var(--muted-foreground)",
  info: "var(--info)",
  debug: "color-mix(in oklab, var(--muted-foreground) 40%, var(--background))",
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
