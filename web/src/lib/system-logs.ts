import { useQuery } from "@tanstack/react-query"

import { getJSON, putJSON } from "@/lib/api"

export const logLevels = ["debug", "info", "warn", "error"] as const
export type LogLevel = (typeof logLevels)[number]

/** How long a level change lasts; "restart" keeps it until Flowmon restarts. */
export const levelDurations = [
  { value: "15m", label: "for 15 minutes" },
  { value: "1h", label: "for 1 hour" },
  { value: "restart", label: "until restart" },
] as const
export type LevelDuration = (typeof levelDurations)[number]["value"]

export type SystemLogLevel = {
  level: LogLevel
  /** What Flowmon started with (FLOWMON_LOG_LEVEL) and goes back to. */
  base: LogLevel
  /** When the level goes back by itself. Absent for "until restart" and for the base level. */
  revertAt?: string
  /** The server's clock, so the countdown doesn't depend on the browser's. */
  now: string
  ring: { size: number; len: number }
  retentionDays: number
  /** The Logs retention, which also caps Flowmon's own logs. */
  logsRetentionDays: number
  /** The shorter of the two: what applies now. */
  effectiveRetentionDays: number
  /** Records the Log Store queue turned away since start. */
  dropped: number
}

export const systemLogLevelKey = ["system-logs", "level"]

export const fetchSystemLogLevel = (signal?: AbortSignal) => getJSON<SystemLogLevel>("/api/system-logs/level", signal)

export const useSystemLogLevel = () =>
  useQuery({ queryKey: systemLogLevelKey, queryFn: ({ signal }) => fetchSystemLogLevel(signal), refetchInterval: 15_000 })

export type SystemLogLevelQuery = ReturnType<typeof useSystemLogLevel>

export const setSystemLogLevel = (level: LogLevel, duration: LevelDuration) =>
  putJSON<SystemLogLevel>("/api/system-logs/level", { level, duration })

export const setSystemLogRetention = (days: number) => putJSON<SystemLogLevel>("/api/system-logs/retention", { days })

/** How long until `iso`, as "14 minutes" or "1 hour 5 minutes", by the server's clock at `now`. */
export function formatRevert(iso: string, now: string): string {
  const minutes = Math.max(0, Math.ceil((new Date(iso).getTime() - new Date(now).getTime()) / 60_000))
  if (minutes < 1) return "less than a minute"
  const h = Math.floor(minutes / 60)
  const m = minutes % 60
  const part = (n: number, unit: string) => `${n} ${unit}${n === 1 ? "" : "s"}`
  return [h > 0 ? part(h, "hour") : "", m > 0 ? part(m, "minute") : ""].filter(Boolean).join(" ")
}

const capitalise = (s: string) => s[0].toUpperCase() + s.slice(1)

/**
 * The Log level row's summary: the level, and for one that is only on for a while, when it goes
 * back. `temporary` opens the row by itself.
 */
export function levelSummary(state: SystemLogLevel): { label: string; detail?: string; temporary: boolean } {
  const label = capitalise(state.level)
  if (state.revertAt) return { label, detail: `back to ${capitalise(state.base)} in ${formatRevert(state.revertAt, state.now)}`, temporary: true }
  if (state.level !== state.base) return { label, detail: `until Flowmon restarts, then ${capitalise(state.base)}`, temporary: true }
  return { label, temporary: false }
}
