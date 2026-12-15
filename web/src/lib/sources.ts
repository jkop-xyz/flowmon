import { useQuery } from "@tanstack/react-query"

import { fetchSources, type DataSource, type ExporterStatus, type SourceKind } from "@/lib/api"
import { formatAgo } from "@/lib/format"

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
export function sourcesLink(kind: string, source?: string) {
  const query = source ? `?${new URLSearchParams({ [kind]: source })}` : ""
  return `/sources${query}#${kindAnchor(kind)}`
}

/**
 * The URL that points at one source of a kind (or "new" for its add form), or at none: one
 * pointer, so the picks of the other kinds go. Other params stay. A pick comes with the
 * kind's `#kind-…` hash, so it opens the row; clearing one doesn't.
 */
export function pickedLocation(search: URLSearchParams, kinds: string[], kind: string, id: string | null) {
  const next = new URLSearchParams(search)
  for (const k of kinds) next.delete(k)
  if (id) next.set(kind, id)
  const query = next.toString()
  return { search: query && `?${query}`, hash: id ? `#${kindAnchor(kind)}` : "" }
}

/** How a row's state reads: the dot, and the colour of its text. */
export type Tone = "ok" | "warning" | "failing" | "idle"

export type RowSummary = { text: string; tone: Tone }

/** The health of one kind in a few words: "2 collecting", "1 failing · 1 collecting", "None yet". */
export function kindSummary(sources: DataSource[]): RowSummary {
  const count = (state: DataSource["health"]["state"]) => sources.filter((s) => s.health.state === state).length
  const failing = count("failing")
  const collecting = count("ok")
  const parts = [
    { n: failing, label: "failing" },
    { n: collecting, label: "collecting" },
    { n: count("starting"), label: "starting" },
    { n: count("disabled"), label: "off" },
  ]
    .filter(({ n }) => n > 0)
    .map(({ n, label }) => `${n} ${label}`)
  return {
    text: parts.length > 0 ? parts.join(" · ") : "None yet",
    tone: failing > 0 ? "failing" : collecting > 0 ? "ok" : "idle",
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

/** The page summary: everything Flowmon takes data from (Data Sources and approved Exporters), and what is working. */
export function sourceTotals(sources: DataSource[], exporters: ExporterStatus[], now: number) {
  const approved = exporters.filter((e) => e.approval === "approved")
  return {
    sources: sources.length + approved.length,
    collecting:
      sources.filter((s) => s.health.state === "ok").length + approved.filter((e) => isReceiving(e, now)).length,
    failing: sources.filter((s) => s.health.state === "failing").length,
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

/** When a source last got something, on its row: "9 s ago · 20 new", "No lines for 42 min". */
export function sourceNote(s: DataSource, now: number): RowSummary {
  const h = s.health
  switch (h.state) {
    case "failing":
      return {
        text: h.lastSuccess
          ? `No ${idleNouns[s.kind] ?? "data"} for ${formatQuiet(Math.max(0, now - new Date(h.lastSuccess).getTime()) / 1000)}`
          : "Failing",
        tone: "failing",
      }
    case "ok":
      return {
        text: [h.lastSuccess ? formatAgo(h.lastSuccess, now) : "Collecting", h.detail].filter(Boolean).join(" · "),
        tone: "ok",
      }
    case "starting":
      return { text: "Starting", tone: "idle" }
    case "disabled":
      return { text: "Off", tone: "idle" }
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

const docs = (file: string) => `https://github.com/jkop-xyz/flowmon/blob/main/docs/${file}`

/** The page in the repository's docs that explains a kind. */
export const kindDocs: Record<string, string> = {
  adguard: docs("deploy.md#dns-from-adguard-home"),
  snmp: docs("mikrotik-setup.md#5-snmp-optional-recommended"),
  syslog: docs("logs.md#syslog-routers-nas-boxes-and-other-devices"),
  journal: docs("logs.md#journal-podman-servers-and-systemd-hosts"),
  otlp: docs("logs.md#otlp-logs-stalwart-and-other-opentelemetry-apps"),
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
