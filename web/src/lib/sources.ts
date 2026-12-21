import { useQuery } from "@tanstack/react-query"

import { fetchSources, type DataSource, type ExporterStatus, type SourceKind } from "@/lib/api"
import { formatAgo } from "@/lib/format"
import { sourceStatus, statusWords, type StatusName, type Tone } from "@/lib/status"

export const sourcesKey = ["sources"]

export function useSources() {
  return useQuery({ queryKey: sourcesKey, queryFn: ({ signal }) => fetchSources(signal), refetchInterval: 15_000 })
}

/** What a kind of source is called in lists: "SNMP devices" rather than "SNMP device". */
export function kindPlural(k: SourceKind) {
  return k.name === "snmp" ? "SNMP devices" : k.title
}

/** The page section of one kind's sources. */
export const kindAnchor = (kind: string) => `kind-${kind}`

/** Where a kind's sources are on the Sources page: with one picked, or "new" for its add form. */
export function sourcesLink(kind: string, source?: string, fill: Record<string, string> = {}) {
  const params = new URLSearchParams(source ? { [kind]: source } : {})
  for (const [key, value] of Object.entries(fill)) params.set(fillPrefix + key, value)
  const query = params.toString()
  return `/sources${query && `?${query}`}#${kindAnchor(kind)}`
}

/** A param that fills a field of the add form ("new"): fill.address=192.0.2.1. */
const fillPrefix = "fill."

/** The fields a link fills in the add form. */
export function fillsOf(search: URLSearchParams): Record<string, string> {
  return Object.fromEntries([...search].filter(([k]) => k.startsWith(fillPrefix)).map(([k, v]) => [k.slice(fillPrefix.length), v]))
}

/**
 * The URL that points at one source of a kind (or "new" for its add form), or at none: one
 * pointer, so the picks of the other kinds go, and so do the fields a link filled. Other params stay. A pick comes with the
 * kind's `#kind-…` hash, so it opens the row; clearing one doesn't.
 */
export function pickedLocation(search: URLSearchParams, kinds: string[], kind: string, id: string | null) {
  const next = new URLSearchParams(search)
  for (const k of kinds) next.delete(k)
  // What a link filled in belongs to the form it opened.
  for (const k of Object.keys(fillsOf(search))) next.delete(fillPrefix + k)
  if (id) next.set(kind, id)
  const query = next.toString()
  return { search: query && `?${query}`, hash: id ? `#${kindAnchor(kind)}` : "" }
}

export type RowSummary = { text: string; tone: Tone }

/** The health of one kind in a few words: "2 healthy", "1 failing · 1 healthy", "None yet". */
export function kindSummary(sources: DataSource[]): RowSummary {
  const count = (state: DataSource["health"]["state"]) => sources.filter((s) => s.health.state === state).length
  const failing = count("failing")
  const healthy = count("ok")
  const parts = (["failing", "ok", "starting", "disabled"] as const)
    .map((state) => ({ n: count(state), word: statusWords[sourceStatus[state]].word.toLowerCase() }))
    .filter(({ n }) => n > 0)
    .map(({ n, word }) => `${n} ${word}`)
  return {
    text: parts.length > 0 ? parts.join(" · ") : "None yet",
    tone: failing > 0 ? "failing" : healthy > 0 ? "ok" : "idle",
  }
}

/** An approved Exporter counts as receiving if it sent something in the last two minutes. */
const RECEIVING_WINDOW_MS = 2 * 60 * 1000

export function isReceiving(e: Pick<ExporterStatus, "lastSeen">, now: number) {
  return now - new Date(e.lastSeen).getTime() < RECEIVING_WINDOW_MS
}

/** The Exporters row in a few words: how many are approved, how many wait for a decision, and how many have no WAN Interface marked. */
export function exportersSummary(exporters: ExporterStatus[], now: number, noWan = 0): RowSummary {
  const approved = exporters.filter((e) => e.approval === "approved")
  const waiting = exporters.filter((e) => e.approval === "pending").length
  const parts = [
    approved.length > 0 && `${approved.length} approved`,
    waiting > 0 && `${waiting} waiting for approval`,
    noWan > 0 && `${noWan} without a WAN Interface`,
  ].filter(Boolean)
  return {
    text: parts.length > 0 ? parts.join(" · ") : "None yet",
    tone: waiting > 0 || noWan > 0 ? "warning" : approved.some((e) => isReceiving(e, now)) ? "ok" : "idle",
  }
}

/** The page summary: how many approved Exporters and Data Sources there are. An Exporter is not a Data Source, so they are counted apart. */
export function sourceTotals(sources: DataSource[], exporters: ExporterStatus[]) {
  return {
    exporters: exporters.filter((e) => e.approval === "approved").length,
    dataSources: sources.length,
  }
}

/** What a failing source stopped getting, for "No lines for 42 min". */
const idleNouns: Record<string, string> = {
  adguard: "queries",
  snmp: "polls",
  syslog: "lines",
  journal: "lines",
  otlp: "lines",
}

/** A quiet spell in whole units: "42 min" below two hours, "3 h" above. */
function formatQuiet(seconds: number) {
  return seconds < 7200 ? `${Math.floor(seconds / 60)} min` : `${Math.floor(seconds / 3600)} h`
}

/** A source's state on its row: a shared status word and, after it, when it last got something ("9 s ago · 20 new", "No lines for 42 min"). */
export function sourceNote(s: DataSource, now: number): { status: StatusName; detail?: string } {
  const h = s.health
  const status = sourceStatus[h.state]
  switch (h.state) {
    case "failing":
      return {
        status,
        detail: h.lastSuccess
          ? `No ${idleNouns[s.kind] ?? "data"} for ${formatQuiet(Math.max(0, now - new Date(h.lastSuccess).getTime()) / 1000)}`
          : undefined,
      }
    case "ok":
      return {
        status,
        detail: [h.lastSuccess && formatAgo(h.lastSuccess, now), h.detail].filter(Boolean).join(" · ") || undefined,
      }
    default:
      return { status }
  }
}

/** What a source connects to or listens on, for its row: an address, or the ports a Syslog source listens on. */
export function sourceEndpoint(s: DataSource, kind?: SourceKind) {
  const address = s.settings.url || s.settings.address
  if (address) return address
  if (s.kind !== "syslog") return kind?.receivePath ?? ""
  const setting = (key: string) => s.settings[key] || kind?.fields.find((f) => f.key === key)?.default || ""
  return [
    { label: "UDP", on: "udp", port: "udp_port" },
    { label: "TCP", on: "tcp", port: "tcp_port" },
    { label: "TLS", on: "tls", port: "tls_port" },
  ]
    .filter(({ on }) => setting(on) === "true")
    .map(({ label, port }) => `${label} ${setting(port)}`)
    .join(" · ")
}

/** One heading of the Sources page. Flows holds the Exporters, which aren't a kind of Data Source. */
export type SourceSection = { title: string; exporters: boolean; kinds: SourceKind[] }

const sectionTitles = ["Flows", "DNS", "Network", "Enrichment", "Logs"]

/** The heading a kind sits under. */
function sectionTitle(k: SourceKind) {
  if (k.category === "logs") return "Logs"
  return { adguard: "DNS", snmp: "Network" }[k.name] ?? "Enrichment"
}

/** The headings in order with their kinds: Flows always, the others only with a kind. */
export function sections(kinds: SourceKind[]): SourceSection[] {
  return sectionTitles
    .map((title) => ({ title, exporters: title === "Flows", kinds: kinds.filter((k) => sectionTitle(k) === title) }))
    .filter((s) => s.exporters || s.kinds.length > 0)
}

/** A page of the repository's docs, by its path under docs/: "logs.md#ports-and-docker". */
export const docsLink = (file: string) => `https://github.com/jkop-xyz/flowmon/blob/main/docs/${file}`

/** The page in the repository's docs that explains a kind. */
export const kindDocs: Record<string, string> = {
  adguard: docsLink("deploy.md#dns-from-adguard-home"),
  snmp: docsLink("mikrotik-setup.md#5-snmp-optional-recommended"),
  syslog: docsLink("logs.md#syslog-routers-nas-boxes-and-other-devices"),
  journal: docsLink("logs.md#journal-podman-servers-and-systemd-hosts"),
  otlp: docsLink("logs.md#otlp-logs-stalwart-and-other-opentelemetry-apps"),
}

const subtitles: Record<string, string> = {
  adguard: "Every DNS lookup, which Device asked, and what was blocked",
  snmp: "Interface counters, health and neighbors, every minute",
  syslog: "Routers, NAS boxes and anything that speaks syslog",
  journal: "systemd-journal-upload from Podman and systemd hosts",
  otlp: "Stalwart and other OpenTelemetry apps",
}

/** One line under a kind's name; for a kind this list doesn't know, the first sentence of its description. */
export function kindSubtitle(k: SourceKind) {
  return subtitles[k.name] ?? k.description.split(/(?<=\.)\s/)[0]
}
