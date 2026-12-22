import { getJSON, putJSON } from "@/lib/api"

export type AuditEntry = {
  id: string
  at: string
  /** Who did it; for a failed sign-in, the name that was tried. */
  username: string
  tokenId?: string
  tokenName?: string
  clientIp: string
  /** The permission and a short verb, such as "exporters:write approve". */
  action: string
  targetKind?: string
  target?: string
  summary?: string
  outcome: "ok" | "failed"
}

/** What the filters of the audit log select. Empty fields match everything. */
export type AuditFilters = { user: string; action: string; target: string; range: AuditRange }

export type AuditRange = "24h" | "7d" | "30d" | "90d" | "365d" | "all"

export const auditRanges: { value: AuditRange; label: string; ms: number }[] = [
  { value: "24h", label: "Last 24 hours", ms: 86_400_000 },
  { value: "7d", label: "Last 7 days", ms: 7 * 86_400_000 },
  { value: "30d", label: "Last 30 days", ms: 30 * 86_400_000 },
  { value: "90d", label: "Last 90 days", ms: 90 * 86_400_000 },
  { value: "365d", label: "Last year", ms: 365 * 86_400_000 },
  { value: "all", label: "All time", ms: 0 },
]

export const emptyAuditFilters: AuditFilters = { user: "", action: "", target: "", range: "30d" }

/** The query string of a filter; `now` is when "last 7 days" is counted back from. */
export function auditQuery(f: AuditFilters, now: number): URLSearchParams {
  const p = new URLSearchParams()
  if (f.user.trim()) p.set("user", f.user.trim())
  if (f.action.trim()) p.set("action", f.action.trim())
  if (f.target.trim()) p.set("target", f.target.trim())
  const range = auditRanges.find((r) => r.value === f.range)
  if (range && range.ms > 0) p.set("from", new Date(now - range.ms).toISOString().replace(/\.\d+Z$/, "Z"))
  return p
}

export type AuditPage = { entries: AuditEntry[]; hasMore: boolean; retentionDays: number }

export const auditPageSize = 100

export const fetchAudit = (f: AuditFilters, now: number, offset: number, signal?: AbortSignal) => {
  const p = auditQuery(f, now)
  p.set("limit", String(auditPageSize))
  if (offset > 0) p.set("offset", String(offset))
  return getJSON<AuditPage>(`/api/audit?${p}`, signal)
}

/** The newest entry that changed something, for the Audit log's row on Settings: no sign-in. */
export const fetchLastAuditChange = (signal?: AbortSignal) =>
  getJSON<AuditPage>("/api/audit?kind=change&limit=1", signal).then((p) => p.entries[0] ?? null)

export const auditExportURL = (f: AuditFilters, now: number) => `/api/audit/export?${auditQuery(f, now)}`

export const saveAuditRetention = (days: number) => putJSON<{ retentionDays: number }>("/api/audit/retention", { days })

/** An action as people read it: "exporters:write approve" is "Approve · exporters". */
export function actionLabel(action: string): string {
  const [first, ...rest] = action.split(" ")
  if (first.includes(":") && rest.length > 0) return `${rest.join(" ")} · ${first}`
  return action
}

/** Where a row's target lives in the UI, or undefined when it has no page. */
export function targetLink(e: Pick<AuditEntry, "targetKind" | "target">): string | undefined {
  if (!e.target) return undefined
  switch (e.targetKind) {
    case "devices":
    case "device-labels":
      return `/devices/${encodeURIComponent(e.target)}`
    case "exporters":
      return "/sources"
    case "users":
      return "/settings/users"
    default:
      return undefined
  }
}

/** The audit log's state when another page links to it: filter by one user or one target. */
export type AuditLinkState = Partial<Pick<AuditFilters, "user" | "target">>
