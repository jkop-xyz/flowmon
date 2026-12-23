import { emptyView, flowmonSource, withLogView, type LogIP, type LogLine, type LogView } from "@/lib/logs"
import { windowSearch } from "@/lib/time-range"
import type { WindowSubject } from "@/lib/window-pivots"

/** How far either side of a line's time the Flows and pages it links to look. */
export const AROUND_LINE_MS = 10 * 60_000

/** The page of an address: its Local Host page, or its Remote IP page. */
export function addressPath(ip: Pick<LogIP, "address" | "local">): string {
  return ip.local ? `/hosts/${ip.address}` : `/remote/${ip.address}`
}

/** `?from=&to=` around a moment, for a page that should open on the time of a line. */
export function aroundSearch(iso: string, spanMs = AROUND_LINE_MS): string {
  const t = new Date(iso).getTime()
  return windowSearch("", new Date(t - spanMs), new Date(t + spanMs))
}

/** The Flow Explorer on an address, around a line's time. A Local Host's Flows are filtered by host, a Remote IP's by remote. */
export function flowsAround(ip: Pick<LogIP, "address" | "local">, iso: string): { pathname: string; search: string } {
  const params = new URLSearchParams(aroundSearch(iso))
  params.set(ip.local ? "host" : "remote", ip.address)
  return { pathname: "/flows", search: `?${params}` }
}

/** The Logs page with this filter alone. `search` is a window (`windowSearch`), where the link is about one. */
export function logsWith(filter: Partial<LogView>, search = ""): { pathname: string; search: string } {
  const params = withLogView(new URLSearchParams(search), { ...emptyView, ...filter })
  return { pathname: "/logs", search: `?${params}` }
}

/** How far either side of a line "± 2 min from this host" looks. */
export const AROUND_HOST_MS = 2 * 60_000

/**
 * Every line of a line's host (else its Data Source) in the minutes around it, on the page at `pathname`,
 * with the other filters cleared: what happened there just before and after.
 */
export function hostAround(line: LogLine, pathname: string): { pathname: string; search: string } {
  const filter: Partial<LogView> = line.host ? { host: line.host } : { source: line.source }
  const params = withLogView(new URLSearchParams(aroundSearch(line.time, AROUND_HOST_MS)), {
    ...emptyView,
    ...filter,
    own: line.source === flowmonSource || undefined,
  })
  return { pathname, search: `?${params}` }
}

/** The addresses a line names, each once: its sender first, then its fields'. */
export function lineAddresses(line: LogLine): LogIP[] {
  const seen = new Set<string>()
  return (line.ips ?? []).filter((ip) => !seen.has(ip.address) && seen.add(ip.address))
}

/**
 * What a window picked on the Logs histogram is about, from the view's filters: a Device or the address lines
 * come from, else the address lines name (a Local Host's when a shown line says so), else everything.
 */
export function logsWindowSubject(view: LogView, lines: LogLine[]): WindowSubject {
  if (view.device) return { kind: "host", host: `device:${view.device}` }
  if (view.address) return { kind: "host", host: view.address }
  if (view.mention) {
    const local = lines.some((l) => l.ips?.some((ip) => ip.address === view.mention && ip.local))
    return { kind: "address", address: view.mention, local }
  }
  return { kind: "all" }
}

/** The Logs page on the lines that name an address, around a time when one is given. */
export function mentionsLink(address: string, iso?: string): { pathname: string; search: string } {
  return logsWith({ mention: address }, iso ? aroundSearch(iso) : "")
}

/**
 * What to ask the log API for "Log lines from this host at this time" on a Flow: lines
 * from the Local Host's address, or its Device, across the Flow's span with a minute of slack.
 */
export function flowLogQuery(localHost: string, startISO: string, endISO: string): URLSearchParams {
  const slack = 60_000
  return new URLSearchParams({
    address: localHost,
    from: new Date(new Date(startISO).getTime() - slack).toISOString(),
    to: new Date(new Date(endISO).getTime() + slack + 1000).toISOString(),
  })
}
