const numberFormat = new Intl.NumberFormat()

export function formatNumber(n: number): string {
  return numberFormat.format(n)
}

export const byteUnits = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"]

/** Volumes are shown in bytes (rates use bits/s elsewhere). */
export function formatBytes(n: number): string {
  let value = n
  let unit = 0
  while (value >= 1024 && unit < byteUnits.length - 1) {
    value /= 1024
    unit++
  }
  return `${value.toFixed(unit === 0 || value >= 100 ? 0 : 1)} ${byteUnits[unit]}`
}

const relative = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" })

export function formatAgo(iso: string, now: number): string {
  const seconds = Math.round((new Date(iso).getTime() - now) / 1000)
  const abs = Math.abs(seconds)
  if (abs < 60) return relative.format(seconds, "second")
  if (abs < 3600) return relative.format(Math.round(seconds / 60), "minute")
  if (abs < 86400) return relative.format(Math.round(seconds / 3600), "hour")
  return relative.format(Math.round(seconds / 86400), "day")
}

/** Full date and time in the browser's time zone, for tooltips. */
export function formatDateTime(iso: string): string {
  return new Date(iso).toLocaleString()
}

/** A calendar date, as MikroTik dates releases and notices (midnight UTC). */
export function formatDate(iso: string): string {
  return new Date(iso).toLocaleDateString(undefined, { dateStyle: "medium", timeZone: "UTC" })
}

const bitUnits = ["bit/s", "kbit/s", "Mbit/s", "Gbit/s", "Tbit/s"]

/** Rates are shown in bits per second (decimal units, like link speeds). */
export function formatBitsPerSecond(bps: number): string {
  let value = bps
  let unit = 0
  while (value >= 1000 && unit < bitUnits.length - 1) {
    value /= 1000
    unit++
  }
  const digits = value === 0 || value >= 100 || unit === 0 ? 0 : value >= 10 ? 1 : 2
  return `${value.toFixed(digits)} ${bitUnits[unit]}`
}

/** Axis ticks: times for short ranges, dates and times for longer ones. */
export function formatTick(ms: number, rangeMs: number): string {
  const d = new Date(ms)
  if (rangeMs <= 24 * 3600_000) return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
  return d.toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" })
}

/** An exact window in the browser's locale and time zone: "5 Dec, 08:55–09:04", or "5 Dec 22:00 – 6 Dec 01:00" across days. */
export function formatWindow(from: Date, to: Date, locale?: string, now?: Date): string {
  const date = (d: Date) => d.toLocaleDateString(locale, { day: "numeric", month: "short" })
  const time = (d: Date) => d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" })
  // With `now`, today's date reads "Today": "Today 17:00–17:10".
  const day = (d: Date) => (now && d.toDateString() === now.toDateString() ? "Today" : date(d))
  if (date(from) === date(to)) {
    return now && from.toDateString() === now.toDateString()
      ? `Today ${time(from)}–${time(to)}`
      : `${date(from)}, ${time(from)}–${time(to)}`
  }
  return `${day(from)} ${time(from)} – ${day(to)} ${time(to)}`
}

/** Which time an answer from the Remote IP lists counts: a list can't be cut, so all of its hour or UTC day counts. */
export function countedNote(r: { source?: string; from: string; to: string }): string {
  const unit = r.source === "day" ? "day (UTC)" : "hour"
  return `Counted by the ${unit}, from ${formatDateTime(r.from)} to ${formatDateTime(r.to)}.`
}

/** Durations in one short style everywhere: "0.5 s", "45 s", "2.3 min", "5 min", "1 h". */
export function formatSeconds(s: number): string {
  const abs = Math.abs(s)
  const trim = (v: number, digits: number) => String(Number(v.toFixed(digits)))
  if (abs < 10) return `${trim(s, 1)} s`
  if (abs < 120) return `${Math.round(s)} s`
  if (abs < 7200) return `${trim(s / 60, 1)} min`
  return `${trim(s / 3600, 1)} h`
}

/** An hour bucket, e.g. "Wed 14:00". */
export function formatHour(iso: string): string {
  return new Date(iso).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" })
}

/**
 * Value axis ticks from 0 on round steps (1, 2, 2.5 or 5 times a power of ten), about
 * `count` intervals, the last at or above `max`, so the highest point never touches the
 * top of the chart. Empty for a `max` of 0 or less.
 */
export function niceTicks(max: number, count = 4): number[] {
  if (!(max > 0)) return []
  const raw = max / count
  const power = 10 ** Math.floor(Math.log10(raw))
  const step = [1, 2, 2.5, 5, 10].map((m) => m * power).find((s) => s >= raw) ?? 10 * power
  const top = Math.ceil(max / step - 1e-9) * step
  return Array.from({ length: Math.round(top / step) + 1 }, (_, i) => Number((i * step).toPrecision(12)))
}

/** A rate for an axis tick: as formatBitsPerSecond, without the ".00" a round tick gets ("1 Gbit/s"). */
export function formatBitsAxis(bps: number): string {
  return formatBitsPerSecond(bps).replace(/\.0+ /, " ")
}

const tickSteps = [60, 120, 300, 600, 900, 1800, 3600, 7200, 10800, 21600, 43200, 86400].map((s) => s * 1000)

/** Evenly spaced axis ticks on round times (every 2 min, 1 h, 6 h …), about `count` of them. */
export function timeTicks(start: number, end: number, count = 7): number[] {
  const step = tickSteps.find((s) => (end - start) / s <= count) ?? tickSteps[tickSteps.length - 1]
  // Align to local wall-clock time, so ticks land on :00, :05 and so on.
  const offset = new Date(start).getTimezoneOffset() * 60_000
  const first = Math.ceil((start - offset) / step) * step + offset
  const out: number[] = []
  for (let t = first; t <= end; t += step) out.push(t)
  return out
}

const protocolNames: Record<number, string> = {
  1: "ICMP",
  2: "IGMP",
  6: "TCP",
  17: "UDP",
  41: "IPv6-in-IPv4",
  47: "GRE",
  50: "ESP",
  58: "ICMPv6",
  89: "OSPF",
  132: "SCTP",
}

export function protocolName(n: number): string {
  return protocolNames[n] ?? `IP protocol ${n}`
}

const percent = new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 0 })

/** How much of a total is estimated: "about 40%", "under 1%" rather than "0%", "nearly all" or "all". */
export function estimateShare(estimated: number, total: number): string {
  const share = total > 0 ? estimated / total : 0
  if (share >= 0.9999) return "all"
  if (share >= 0.995) return "nearly all"
  if (share < 0.01) return "under 1%"
  return `about ${percent.format(share)}`
}

/** A row's bytes for a BytesColumn. */
export function bytesOf(item: { receivedBytes: number; sentBytes: number; totalBytes: number }, column: string) {
  return column === "received" ? item.receivedBytes : column === "sent" ? item.sentBytes : item.totalBytes
}

/** "6 s ago", "3 min ago": short enough for the header, ticking with `now`. */
export function shortAgo(ms: number, now: number): string {
  const seconds = Math.max(0, Math.round((now - ms) / 1000))
  if (seconds < 60) return `${seconds} s ago`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago`
  return `${Math.floor(seconds / 86400)} d ago`
}

/** A time of day, as the browser writes it: "17:42", or "17:42:09" with `seconds`. */
export const clockTime = (ms: number, seconds = false) =>
  new Date(ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: seconds ? "2-digit" : undefined })
